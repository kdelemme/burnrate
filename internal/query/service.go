package query

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"

	"slo-clickhouse/internal/slo"
	"slo-clickhouse/internal/store"
)

// ErrNotSupportedYet is returned for SLO variants (budgeting method × window
// type) whose views are not implemented yet: everything but occurrences with
// rolling windows until Phase 6.
var ErrNotSupportedYet = errors.New("not supported yet")

// Parameter error codes.
const (
	CodeInvalidValue = slo.CodeInvalidValue
	CodeInvalidRange = "invalid_range"
)

// ParamError is an invalid request parameter (asOf, from, to, step). The API
// maps it to 400.
type ParamError struct {
	Field   string
	Code    string
	Message string
}

func (e *ParamError) Error() string {
	return e.Field + ": " + e.Message
}

// Definitions reads SLO definitions (slo.Service): Get returns
// slo.ErrNotFound for missing or deleted SLOs.
type Definitions interface {
	Get(ctx context.Context, id uuid.UUID) (slo.SLO, error)
	List(ctx context.Context) ([]slo.SLO, error)
}

// WatermarkReader reads rollup watermarks (store.Watermarks).
type WatermarkReader interface {
	GetAll(ctx context.Context) (map[store.WatermarkKey]store.Watermark, error)
}

// Service computes SLO views. Every view reads the serving revision (see
// ServingRevision) and ends at min(asOf, DataUntil).
type Service struct {
	defs   Definitions
	wm     WatermarkReader
	conn   driver.Conn
	now    func() time.Time
	logger *slog.Logger
}

// Option customises NewService.
type Option func(*Service)

// WithClock overrides the time source (tests).
func WithClock(now func() time.Time) Option {
	return func(s *Service) { s.now = now }
}

// WithLogger sets the logger (default slog.Default()).
func WithLogger(l *slog.Logger) Option {
	return func(s *Service) { s.logger = l }
}

// NewService returns the query service. conn is the app connection
// (slo_app, SELECT on slo.*).
func NewService(defs Definitions, wm WatermarkReader, conn driver.Conn, opts ...Option) *Service {
	s := &Service{defs: defs, wm: wm, conn: conn, now: time.Now, logger: slog.Default()}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// SummaryList is the summary of every SLO (GET /slos/summary).
type SummaryList struct {
	// AsOf is the requested time (default now, future clamped to now)
	// truncated to the minute; each item's AsOf is additionally capped at
	// its own DataUntil.
	AsOf  time.Time `json:"asOf"`
	Items []Summary `json:"items"`
}

// TimeseriesRequest is a timeseries range; zero fields take defaults: To =
// now, From = To − window, Step picked by PickStep.
type TimeseriesRequest struct {
	From, To time.Time
	Step     time.Duration
}

// variant is the (budgeting method × window type) an SLO's views dispatch on.
type variant struct {
	method slo.BudgetingMethod
	window slo.TimeWindowType
}

var occurrencesRolling = variant{slo.BudgetingOccurrences, slo.TimeWindowRolling}

func variantOf(def slo.SLO) variant {
	return variant{def.BudgetingMethod, def.TimeWindow.Type}
}

func notSupported(v variant) error {
	return fmt.Errorf("views of %s budgeting with %s windows: %w", v.method, v.window, ErrNotSupportedYet)
}

// asOfOrNow returns asOf (now when zero or in the future) truncated to the
// minute: rollup rows are whole minutes, so a minute-aligned end is exact.
func (s *Service) asOfOrNow(asOf time.Time) time.Time {
	now := s.now().UTC()
	if asOf.IsZero() || asOf.After(now) {
		asOf = now
	}
	return asOf.UTC().Truncate(time.Minute)
}

// rollingWindowSec is the window length of a rolling SLO in seconds.
func rollingWindowSec(def slo.SLO) (int64, error) {
	w, err := slo.ParseWindow(def.TimeWindow.Type, def.TimeWindow.Duration)
	if err != nil {
		return 0, fmt.Errorf("query: window of %s: %w", def.ID, err)
	}
	if w.Seconds <= 0 {
		return 0, fmt.Errorf("query: window of %s has no fixed length", def.ID)
	}
	return w.Seconds, nil
}

// load returns the definition and its serving revision.
func (s *Service) load(ctx context.Context, id uuid.UUID) (slo.SLO, Serving, error) {
	def, err := s.defs.Get(ctx, id)
	if err != nil {
		return slo.SLO{}, Serving{}, err
	}
	wms, err := s.wm.GetAll(ctx)
	if err != nil {
		return slo.SLO{}, Serving{}, err
	}
	return def, ServingRevision(def, wms), nil
}

// Summary returns one SLO's summary as of asOf (zero = now).
func (s *Service) Summary(ctx context.Context, id uuid.UUID, asOf time.Time) (Summary, error) {
	def, srv, err := s.load(ctx, id)
	if err != nil {
		return Summary{}, err
	}
	asOf = s.asOfOrNow(asOf)
	switch v := variantOf(def); v {
	case occurrencesRolling:
		t, err := occurrencesTarget(def, srv, asOf)
		if err != nil {
			return Summary{}, err
		}
		var res SummaryResult
		if srv.HasData() {
			if res, err = RunSummary(ctx, s.conn, t); err != nil {
				return Summary{}, err
			}
		}
		return buildSummary(def, srv, t, res), nil
	default:
		return Summary{}, notSupported(v)
	}
}

// SummaryAll returns the summary of every SLO as of asOf (zero = now), in
// definition-list order, with one ClickHouse query for all occurrences/
// rolling SLOs. SLOs of variants without views yet are omitted.
func (s *Service) SummaryAll(ctx context.Context, asOf time.Time) (SummaryList, error) {
	defs, err := s.defs.List(ctx)
	if err != nil {
		return SummaryList{}, err
	}
	wms, err := s.wm.GetAll(ctx)
	if err != nil {
		return SummaryList{}, err
	}
	asOf = s.asOfOrNow(asOf)

	type entry struct {
		def    slo.SLO
		srv    Serving
		target SummaryTarget
	}
	entries := make([]entry, 0, len(defs))
	var batch []SummaryTarget
	for _, def := range defs {
		if v := variantOf(def); v != occurrencesRolling {
			s.logger.Debug("summary skipped", slog.String("slo.id", def.ID.String()), slog.Any("err", notSupported(v)))
			continue
		}
		srv := ServingRevision(def, wms)
		t, err := occurrencesTarget(def, srv, asOf)
		if err != nil {
			return SummaryList{}, err
		}
		entries = append(entries, entry{def: def, srv: srv, target: t})
		if srv.HasData() {
			batch = append(batch, t)
		}
	}
	results, err := RunSummaryBatch(ctx, s.conn, batch)
	if err != nil {
		return SummaryList{}, err
	}
	out := SummaryList{AsOf: asOf, Items: make([]Summary, 0, len(entries))}
	for _, e := range entries {
		out.Items = append(out.Items, buildSummary(e.def, e.srv, e.target, results[e.def.ID]))
	}
	return out, nil
}

// occurrencesTarget is the summary input of an occurrences/rolling SLO.
func occurrencesTarget(def slo.SLO, srv Serving, asOf time.Time) (SummaryTarget, error) {
	windowSec, err := rollingWindowSec(def)
	if err != nil {
		return SummaryTarget{}, err
	}
	return SummaryTarget{
		SLOID:     def.ID,
		Revision:  srv.Revision,
		End:       srv.End(asOf),
		WindowSec: uint32(windowSec), //nolint:gosec // ParseWindow bounds rolling windows to 90 days
		Objective: def.Objective.Target,
	}, nil
}

// Timeseries returns one SLO's chart data over req's range. Explicit From/To
// with From ≥ To, and invalid steps, are *ParamError.
func (s *Service) Timeseries(ctx context.Context, id uuid.UUID, req TimeseriesRequest) (Timeseries, error) {
	if !req.From.IsZero() && !req.To.IsZero() && !req.From.Before(req.To) {
		return Timeseries{}, &ParamError{Field: "from", Code: CodeInvalidRange, Message: "from must be before to"}
	}
	def, srv, err := s.load(ctx, id)
	if err != nil {
		return Timeseries{}, err
	}
	switch v := variantOf(def); v {
	case occurrencesRolling:
		return s.timeseriesOccurrencesRolling(ctx, def, srv, req)
	default:
		return Timeseries{}, notSupported(v)
	}
}

func (s *Service) timeseriesOccurrencesRolling(ctx context.Context, def slo.SLO, srv Serving, req TimeseriesRequest) (Timeseries, error) {
	windowSec, err := rollingWindowSec(def)
	if err != nil {
		return Timeseries{}, err
	}
	window := time.Duration(windowSec) * time.Second

	// to: requested (default now, future clamped to now) to the minute, then
	// capped at the data. from: requested, default to − window.
	uncapped := s.asOfOrNow(req.To)
	to := srv.End(uncapped)
	from := req.From.UTC()
	if from.IsZero() {
		from = to.Add(-window)
	}
	if !from.Before(uncapped) {
		return Timeseries{}, &ParamError{Field: "from", Code: CodeInvalidRange, Message: "from must be before to (and not in the future)"}
	}
	stepTo := to
	if !from.Before(to) {
		// The range lies after the data: still validate the step, return no points.
		stepTo = uncapped
	}
	step, err := PickStep(from, stepTo, windowSec, StepOptions{Requested: req.Step})
	if err != nil {
		return Timeseries{}, err
	}
	from = AlignDown(from, step)
	if to.Before(from) {
		to = from
	}

	out := Timeseries{
		SLOID:       def.ID,
		Revision:    srv.Revision,
		Backfilling: srv.Backfilling,
		From:        from,
		To:          to,
		Step:        FormatStep(step),
		StepSeconds: int64(step / time.Second),
		Objective:   def.Objective.Target,
		Points:      []Point{},
	}
	if srv.HasData() {
		du := srv.DataUntil
		out.DataUntil = &du
		out.Points, err = RunTimeseries(ctx, s.conn, TimeseriesTarget{
			SLOID: def.ID, Revision: srv.Revision,
			From: from, To: to, Step: step,
			WindowSec: windowSec, Objective: def.Objective.Target,
		})
		if err != nil {
			return Timeseries{}, err
		}
	}
	return out, nil
}
