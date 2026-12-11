package query

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"

	"slo-clickhouse/internal/slo"
)

// BurnWindow is a trailing window whose burn rate a summary reports.
type BurnWindow struct {
	// Name is the JSON key in Summary.BurnRates, e.g. "5m".
	Name    string
	Seconds uint32
}

// BurnWindows are the summary's burn-rate windows (doc "Views").
var BurnWindows = []BurnWindow{
	{Name: "5m", Seconds: 5 * 60},
	{Name: "1h", Seconds: 60 * 60},
	{Name: "6h", Seconds: 6 * 60 * 60},
	{Name: "24h", Seconds: 24 * 60 * 60},
}

// maxBurnSeconds is the longest burn window; summaries read
// max(window, maxBurnSeconds) of rollup before the end.
const maxBurnSeconds = 24 * 60 * 60

// Summary is the state of one SLO as of a point in time (occurrences
// budgeting). Ratios are nil (JSON null) when the window has no events.
type Summary struct {
	SLOID uuid.UUID `json:"sloId"`
	// Revision is the serving revision (see ServingRevision).
	Revision uint32 `json:"revision"`
	// Backfilling is set when the served revision's backfill is incomplete.
	Backfilling bool `json:"backfilling"`
	// AsOf is the effective end of the window (exclusive): the requested time
	// (default now, future clamped to now) truncated to the minute and capped
	// at DataUntil.
	AsOf time.Time `json:"asOf"`
	// DataUntil is the serving revision's rollup watermark (exclusive end of
	// rolled-up data); nil before the worker starts its backfill.
	DataUntil *time.Time `json:"dataUntil"`
	// WindowStart is AsOf minus the SLO window (inclusive).
	WindowStart time.Time `json:"windowStart"`
	// Objective is the SLO target, e.g. 0.999.
	Objective float64 `json:"objective"`
	// Good and Total are the event counts in [WindowStart, AsOf).
	Good  uint64 `json:"good"`
	Total uint64 `json:"total"`
	// SLI is Good / Total.
	SLI *float64 `json:"sli"`
	// BudgetRemaining is 1 − (1 − SLI) / (1 − Objective): 1 = untouched,
	// ≤ 0 = exhausted.
	BudgetRemaining *float64 `json:"budgetRemaining"`
	// BurnRates maps each BurnWindows name to (1 − SLI_w) / (1 − Objective)
	// over [AsOf − w, AsOf); nil when that window has no events.
	BurnRates map[string]*float64 `json:"burnRates"`
	// Status is derived by slo.ComputeStatus.
	Status slo.SummaryStatus `json:"status"`
}

// SummaryTarget is one SLO's summary query input.
type SummaryTarget struct {
	SLOID    uuid.UUID
	Revision uint32
	// End is the exclusive end of the window, minute-aligned UTC.
	End time.Time
	// WindowSec is the SLO window length in seconds.
	WindowSec uint32
	// Objective is the SLO target in (0, 1).
	Objective float64
}

// readStart is the earliest rollup minute the target needs: the window start
// or the longest burn window's start, whichever is earlier.
func (t SummaryTarget) readStart() time.Time {
	return t.End.Add(-time.Duration(max(t.WindowSec, maxBurnSeconds)) * time.Second)
}

// SummaryResult is the raw summary query output for one SLO: window sums and
// the ratios computed by ClickHouse (nil when the window has no events).
type SummaryResult struct {
	Good, Total uint64
	SLI, Budget *float64
	Burns       []*float64 // in BurnWindows order
}

// SLIExpr is the SLI of summed good/total: NULL when total is 0.
func SLIExpr(good, total string) string {
	return "(" + good + ") / nullIf(" + total + ", 0)"
}

// BudgetRemainingExpr is 1 − (1 − sli) / (1 − obj); NULL when sli is NULL.
func BudgetRemainingExpr(sli, obj string) string {
	return "1 - (1 - (" + sli + ")) / (1 - (" + obj + "))"
}

// BurnRateExpr is the occurrences burn rate (1 − good/total) / (1 − obj) of
// summed good/total over a window; NULL when total is 0. The Phase 7
// evaluator reuses it.
func BurnRateExpr(good, total, obj string) string {
	return "(1 - " + SLIExpr(good, total) + ") / (1 - (" + obj + "))"
}

// summaryColumns is the select list shared by the single and batched summary
// queries: good_w, total_w, sli, budget, then burn_<name> per BurnWindows.
// col qualifies rollup columns (e.g. "r."), end/window/obj are SQL
// expressions for the target's window end (DateTime), window length (seconds)
// and objective. Rows must already be restricted to [readStart, end).
func summaryColumns(col, end, window, obj string) string {
	sumSince := func(what, seconds string) string {
		return "sumIf(" + col + what + ", " + col + "ts >= " + end + " - toIntervalSecond(" + seconds + "))"
	}
	cols := []string{
		sumSince("good", window) + " AS good_w",
		sumSince("total", window) + " AS total_w",
		SLIExpr("good_w", "total_w") + " AS sli",
		BudgetRemainingExpr("sli", obj) + " AS budget",
	}
	for _, w := range BurnWindows {
		sec := strconv.FormatUint(uint64(w.Seconds), 10)
		cols = append(cols, BurnRateExpr(sumSince("good", sec), sumSince("total", sec), obj)+" AS burn_"+w.Name)
	}
	return strings.Join(cols, ",\n  ")
}

// SummarySQL is the single-SLO summary query (doc "Queries" → Summary): one
// pass over [lo, asOf) with sumIf per window. Parameters: id (UUID),
// rev (UInt32), asOf (DateTime, exclusive end), lo (DateTime, readStart),
// window (UInt32 seconds), obj (Float64).
var SummarySQL = "SELECT\n  " +
	summaryColumns("", "{asOf:DateTime('UTC')}", "{window:UInt32}", "{obj:Float64}") + `
FROM slo.rollup_1m FINAL
WHERE slo_id = {id:UUID} AND revision = {rev:UInt32}
  AND ts >= {lo:DateTime('UTC')} AND ts < {asOf:DateTime('UTC')}`

// SummaryBatchSQL is the summary query for many SLOs at once (GET
// /slos/summary): the targets are an inline table built from parallel array
// parameters with arrayZip/arrayJoin, joined to slo.rollup_1m FINAL on
// (slo_id, revision), each SLO with its own end, window and objective.
// SLOs without rows in their range produce no output row. Parameters:
// ids (Array(UUID)), revs (Array(UInt32)), ends (Array(DateTime)),
// windows (Array(UInt32)), objs (Array(Float64)), plus lo/hi (DateTime): the
// union of all read ranges, for primary-key pruning.
var SummaryBatchSQL = "SELECT\n  p.slo_id AS sid,\n  " +
	summaryColumns("r.", "p.end", "p.window_sec", "any(p.obj)") + `
FROM slo.rollup_1m AS r FINAL
INNER JOIN (
  SELECT tupleElement(x, 1) AS slo_id, tupleElement(x, 2) AS rev, tupleElement(x, 3) AS end,
    tupleElement(x, 4) AS window_sec, tupleElement(x, 5) AS obj
  FROM (SELECT arrayJoin(arrayZip({ids:Array(UUID)}, {revs:Array(UInt32)}, {ends:Array(DateTime('UTC'))},
    {windows:Array(UInt32)}, {objs:Array(Float64)})) AS x)
) AS p ON r.slo_id = p.slo_id AND r.revision = p.rev
WHERE r.slo_id IN {ids:Array(UUID)} AND r.ts >= {lo:DateTime('UTC')} AND r.ts < {hi:DateTime('UTC')}
  AND r.ts >= p.end - toIntervalSecond(greatest(p.window_sec, ` + strconv.Itoa(maxBurnSeconds) + `)) AND r.ts < p.end
GROUP BY p.slo_id`

// ParamTime formats a time for a {name:DateTime('UTC')} parameter.
func ParamTime(t time.Time) string {
	return t.UTC().Format(time.DateTime)
}

func paramFloat(f float64) string {
	return strconv.FormatFloat(f, 'g', -1, 64)
}

// RunSummary runs SummarySQL for one target.
func RunSummary(ctx context.Context, conn driver.Conn, t SummaryTarget) (SummaryResult, error) {
	ctx = clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{
		"id":     t.SLOID.String(),
		"rev":    strconv.FormatUint(uint64(t.Revision), 10),
		"asOf":   ParamTime(t.End),
		"lo":     ParamTime(t.readStart()),
		"window": strconv.FormatUint(uint64(t.WindowSec), 10),
		"obj":    paramFloat(t.Objective),
	}))
	rows, err := conn.Query(ctx, SummarySQL)
	if err != nil {
		return SummaryResult{}, fmt.Errorf("query: summary of %s: %w", t.SLOID, err)
	}
	defer func() { _ = rows.Close() }()
	var res SummaryResult
	if rows.Next() {
		dest, finish := scanDest(&res)
		if err := rows.Scan(dest...); err != nil {
			return SummaryResult{}, fmt.Errorf("query: scan summary of %s: %w", t.SLOID, err)
		}
		finish()
	}
	if err := rows.Err(); err != nil {
		return SummaryResult{}, fmt.Errorf("query: read summary of %s: %w", t.SLOID, err)
	}
	return res, nil
}

// RunSummaryBatch runs SummaryBatchSQL for all targets in one query. SLOs
// with no rollup rows in their range are absent from the result.
func RunSummaryBatch(ctx context.Context, conn driver.Conn, targets []SummaryTarget) (map[uuid.UUID]SummaryResult, error) {
	out := make(map[uuid.UUID]SummaryResult, len(targets))
	if len(targets) == 0 {
		return out, nil
	}
	ids := make([]string, len(targets))
	revs := make([]string, len(targets))
	ends := make([]string, len(targets))
	windows := make([]string, len(targets))
	objs := make([]string, len(targets))
	lo, hi := targets[0].readStart(), targets[0].End
	for i, t := range targets {
		ids[i] = "'" + t.SLOID.String() + "'"
		revs[i] = strconv.FormatUint(uint64(t.Revision), 10)
		ends[i] = "'" + ParamTime(t.End) + "'"
		windows[i] = strconv.FormatUint(uint64(t.WindowSec), 10)
		objs[i] = paramFloat(t.Objective)
		if s := t.readStart(); s.Before(lo) {
			lo = s
		}
		if t.End.After(hi) {
			hi = t.End
		}
	}
	arr := func(items []string) string { return "[" + strings.Join(items, ",") + "]" }
	ctx = clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{
		"ids":     arr(ids),
		"revs":    arr(revs),
		"ends":    arr(ends),
		"windows": arr(windows),
		"objs":    arr(objs),
		"lo":      ParamTime(lo),
		"hi":      ParamTime(hi),
	}))
	rows, err := conn.Query(ctx, SummaryBatchSQL)
	if err != nil {
		return nil, fmt.Errorf("query: batched summary of %d SLOs: %w", len(targets), err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			id  uuid.UUID
			res SummaryResult
		)
		dest, finish := scanDest(&res)
		if err := rows.Scan(append([]any{&id}, dest...)...); err != nil {
			return nil, fmt.Errorf("query: scan batched summary: %w", err)
		}
		finish()
		out[id] = res
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query: read batched summary: %w", err)
	}
	return out, nil
}

// scanDest returns scan destinations for summaryColumns and a function that
// moves the scanned burn rates into res.
func scanDest(res *SummaryResult) ([]any, func()) {
	burns := make([]*float64, len(BurnWindows))
	dest := []any{&res.Good, &res.Total, &res.SLI, &res.Budget}
	for i := range burns {
		dest = append(dest, &burns[i])
	}
	return dest, func() { res.Burns = burns }
}

// finite drops NaN and ±Inf so they are never serialised (JSON has no
// representation for them); they cannot occur for objectives in (0, 1).
func finite(p *float64) *float64 {
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) {
		return nil
	}
	return p
}

// buildSummary assembles the API summary from the serving revision, the
// effective end and the query result (zero result = no data).
func buildSummary(def slo.SLO, srv Serving, t SummaryTarget, res SummaryResult) Summary {
	s := Summary{
		SLOID:       def.ID,
		Revision:    srv.Revision,
		Backfilling: srv.Backfilling,
		AsOf:        t.End,
		WindowStart: t.End.Add(-time.Duration(t.WindowSec) * time.Second),
		Objective:   def.Objective.Target,
		Good:        res.Good,
		Total:       res.Total,
		BurnRates:   make(map[string]*float64, len(BurnWindows)),
	}
	if srv.HasData() {
		du := srv.DataUntil
		s.DataUntil = &du
	}
	if res.Total > 0 {
		s.SLI, s.BudgetRemaining = finite(res.SLI), finite(res.Budget)
	}
	for i, w := range BurnWindows {
		var v *float64
		if i < len(res.Burns) {
			v = finite(res.Burns[i])
		}
		s.BurnRates[w.Name] = v
	}
	budget := 0.0
	if s.BudgetRemaining != nil {
		budget = *s.BudgetRemaining
	}
	s.Status = slo.ComputeStatus(res.Total, budget)
	return s
}
