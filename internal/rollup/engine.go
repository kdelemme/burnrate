package rollup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"slo-clickhouse/internal/slo"
	"slo-clickhouse/internal/store"
)

// Definitions lists live (not deleted) SLO definitions (store.Definitions).
type Definitions interface {
	List(ctx context.Context) ([]slo.SLO, error)
}

// WatermarkStore reads and writes rollup watermarks (store.Watermarks).
type WatermarkStore interface {
	Get(ctx context.Context, sloID uuid.UUID, rev uint32) (store.Watermark, bool, error)
	GetAll(ctx context.Context) (map[store.WatermarkKey]store.Watermark, error)
	Upsert(ctx context.Context, wm store.Watermark) error
}

// Computer rolls up one SLO revision over [from, to) (Writer).
type Computer interface {
	Compute(ctx context.Context, def slo.SLO, from, to time.Time) (rows int, err error)
}

// Config holds the engine's timing settings (config SLO_ROLLUP_* and
// SLO_BACKFILL_*, SLO_RAW_RETENTION).
type Config struct {
	// Delay is subtracted from now to absorb source ingestion lag; the live
	// edge is truncMinute(now - Delay).
	Delay time.Duration
	// Overlap is how far behind the watermark each live increment recomputes.
	Overlap time.Duration
	// BackfillChunk is the range computed per backfill step (at least 1m).
	BackfillChunk time.Duration
	// BackfillBudget bounds the time a cycle spends on backfill chunks.
	BackfillBudget time.Duration
	// RawRetention bounds how far back a backfill starts.
	RawRetention time.Duration
}

// Step is an extra per-cycle step run between the live increments and the
// backfill (Phase 7: alert evaluation), so it sees fresh watermarks and is not
// delayed by backfills.
type Step struct {
	Name string
	Run  func(ctx context.Context, now time.Time) error
}

// Stats summarises one cycle.
type Stats struct {
	// SLOs is the number of live definitions.
	SLOs int
	// LiveSLOs/LiveRows: live increments computed and minute rows written.
	LiveSLOs int
	LiveRows int
	// LiveSkipped counts revisions whose range was empty (from >= to).
	LiveSkipped int
	// BackfillStarted counts revisions that got their first watermark.
	BackfillStarted   int
	BackfillChunks    int
	BackfillRows      int
	BackfillCompleted int
	// BackfillPending counts current revisions still backfilling after the cycle.
	BackfillPending int
	// BudgetExhausted is set when the backfill budget ran out with work left.
	BudgetExhausted bool
	// Errors counts per-SLO (and per-step) failures; they do not stop the cycle.
	Errors int
	Took   time.Duration
}

// ErrCycleInProgress is returned by RunCycle while another cycle runs.
var ErrCycleInProgress = errors.New("rollup: cycle already in progress")

// errWatermarkMoved means the watermark changed between the cycle's read and
// its write, e.g. a forced backfill reset it. The engine leaves it alone for
// this cycle.
var errWatermarkMoved = errors.New("rollup: watermark changed concurrently")

// Engine runs the rollup cycle: live increments for revisions whose backfill
// is complete, then backfill chunks within a time budget. Only the current
// revision of live definitions is processed; rows of deleted SLOs and older
// revisions stay until the rollup TTL removes them.
type Engine struct {
	defs   Definitions
	wm     WatermarkStore
	comp   Computer
	cfg    Config
	logger *slog.Logger
	clock  func() time.Time
	steps  []Step

	running  atomic.Bool
	progress map[store.WatermarkKey]backfillProgress // owned by the running cycle
}

// Option customises NewEngine.
type Option func(*Engine)

// WithClock overrides the time source used for budgets, versions and
// durations (tests). The cycle's notion of "now" is RunCycle's argument.
func WithClock(clock func() time.Time) Option {
	return func(e *Engine) { e.clock = clock }
}

// WithLogger sets the logger (default slog.Default()).
func WithLogger(l *slog.Logger) Option {
	return func(e *Engine) { e.logger = l }
}

// WithStepAfterLive adds a step run after the live increments and before the
// backfill. Step errors are logged and counted; they do not stop the cycle.
func WithStepAfterLive(s Step) Option {
	return func(e *Engine) { e.steps = append(e.steps, s) }
}

// NewEngine builds the rollup engine.
func NewEngine(defs Definitions, wm WatermarkStore, comp Computer, cfg Config, opts ...Option) *Engine {
	cfg.BackfillChunk = max(cfg.BackfillChunk, time.Minute)
	e := &Engine{
		defs: defs, wm: wm, comp: comp, cfg: cfg,
		logger: slog.Default(), clock: time.Now,
		progress: map[store.WatermarkKey]backfillProgress{},
	}
	for _, opt := range opts {
		opt(e)
	}
	return e
}

// cycle is the state of one RunCycle.
type cycle struct {
	now  time.Time
	edge time.Time // truncMinute(now - delay): exclusive end of every range
	defs []slo.SLO
	wms  map[store.WatermarkKey]store.Watermark
	// stats accumulates the cycle's counters.
	stats Stats
}

// RunCycle runs one cycle at now: live increments, the after-live steps, then
// backfill within the budget. Failures of individual SLOs are logged and
// counted in Stats.Errors; the returned error is set only when the cycle
// could not run at all (definitions or watermarks unreadable, or another
// cycle in progress).
func (e *Engine) RunCycle(ctx context.Context, now time.Time) (Stats, error) {
	if !e.running.CompareAndSwap(false, true) {
		return Stats{}, ErrCycleInProgress
	}
	defer e.running.Store(false)
	started := e.clock()

	now = now.UTC()
	defs, err := e.defs.List(ctx)
	if err != nil {
		return Stats{}, fmt.Errorf("rollup: list definitions: %w", err)
	}
	wms, err := e.wm.GetAll(ctx)
	if err != nil {
		return Stats{}, fmt.Errorf("rollup: read watermarks: %w", err)
	}
	c := &cycle{now: now, edge: truncMinute(now.Add(-e.cfg.Delay)), defs: defs, wms: wms}
	c.stats.SLOs = len(defs)

	e.live(ctx, c)
	for _, s := range e.steps {
		if err := s.Run(ctx, now); err != nil {
			c.stats.Errors++
			e.logger.Error("worker step failed", slog.String("step", s.Name), slog.Any("err", err))
		}
	}
	e.backfill(ctx, c)

	c.stats.Took = e.clock().Sub(started)
	return c.stats, nil
}

// live recomputes [truncMinute(watermark - overlap), edge) for every current
// revision whose backfill is complete.
func (e *Engine) live(ctx context.Context, c *cycle) {
	for _, def := range c.defs {
		if ctx.Err() != nil {
			return
		}
		key := store.WatermarkKey{SLOID: def.ID, Revision: def.Revision}
		wm, ok := c.wms[key]
		if !ok || !wm.BackfillComplete {
			continue // the backfill step owns it
		}
		from, to := LiveRange(wm.ProcessedUntil, c.now, e.cfg.Delay, e.cfg.Overlap)
		if !from.Before(to) {
			c.stats.LiveSkipped++
			continue
		}
		n, err := e.comp.Compute(ctx, def, from, to)
		if err != nil {
			e.sloError(c, def, "live increment", err)
			continue
		}
		next, err := e.advance(ctx, wm, to, true)
		if err != nil {
			e.advanceError(c, def, err)
			continue
		}
		c.wms[key] = next
		c.stats.LiveSLOs++
		c.stats.LiveRows += n
	}
}

// LiveRange is the live increment range [truncMinute(processedUntil -
// overlap), truncMinute(now - delay)). It is empty (from >= to) when the
// watermark is already at the edge.
func LiveRange(processedUntil, now time.Time, delay, overlap time.Duration) (from, to time.Time) {
	return truncMinute(processedUntil.Add(-overlap)), truncMinute(now.Add(-delay))
}

// advance writes wm with processed_until = max(until, wm.ProcessedUntil)
// (never backwards) and the completion flag. It first re-reads the watermark
// and returns errWatermarkMoved if it changed since the cycle read it, so a
// concurrent forced backfill is not overwritten.
func (e *Engine) advance(ctx context.Context, wm store.Watermark, until time.Time, complete bool) (store.Watermark, error) {
	cur, ok, err := e.wm.Get(ctx, wm.SLOID, wm.Revision)
	if err != nil {
		return wm, err
	}
	if ok && (!cur.UpdatedAt.Equal(wm.UpdatedAt) || !cur.ProcessedUntil.Equal(wm.ProcessedUntil)) {
		return wm, errWatermarkMoved
	}
	next := wm
	if until.After(next.ProcessedUntil) {
		next.ProcessedUntil = until
	}
	next.BackfillComplete = complete
	next.UpdatedAt = e.version(wm.UpdatedAt)
	if err := e.wm.Upsert(ctx, next); err != nil {
		return wm, err
	}
	return next, nil
}

// version returns a ReplacingMergeTree version (ms precision) strictly after
// prev.
func (e *Engine) version(prev time.Time) time.Time {
	t := e.clock().UTC().Truncate(time.Millisecond)
	if !t.After(prev) {
		t = prev.Add(time.Millisecond)
	}
	return t
}

func (e *Engine) sloError(c *cycle, def slo.SLO, op string, err error) {
	c.stats.Errors++
	e.logger.Error("rollup failed", sloAttrs(def), slog.String("op", op), slog.Any("err", err))
}

func (e *Engine) advanceError(c *cycle, def slo.SLO, err error) {
	if errors.Is(err, errWatermarkMoved) {
		e.logger.Info("watermark changed during the cycle (forced backfill?); skipping until next cycle", sloAttrs(def))
		return
	}
	e.sloError(c, def, "write watermark", err)
}

func sloAttrs(def slo.SLO) slog.Attr {
	return slog.Group("slo", slog.String("id", def.ID.String()), slog.Uint64("revision", uint64(def.Revision)))
}

func truncMinute(t time.Time) time.Time {
	return t.UTC().Truncate(time.Minute)
}
