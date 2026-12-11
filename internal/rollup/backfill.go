package rollup

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"slo-clickhouse/internal/slo"
	"slo-clickhouse/internal/store"
)

// MaxBurnWindow is the longest burn-rate window (24h). Backfills reach this
// far before the SLO window so burn rates are defined from the window start.
const MaxBurnWindow = 24 * time.Hour

// WindowLength is the length of def's SLO window as of now. Only rolling
// windows exist until Phase 6, which adds calendar-aligned windows here
// (current period length).
func WindowLength(def slo.SLO, _ time.Time) (time.Duration, error) {
	w, err := slo.ParseWindow(def.TimeWindow.Type, def.TimeWindow.Duration)
	if err != nil {
		return 0, fmt.Errorf("rollup: window of %s: %w", def.ID, err)
	}
	if w.Type != slo.TimeWindowRolling {
		return 0, fmt.Errorf("rollup: %s: %s windows are not supported yet", def.ID, w.Type)
	}
	return time.Duration(w.Seconds) * time.Second, nil
}

// BackfillStart is where a revision's backfill begins:
// max(now - windowLength - MaxBurnWindow, now - rawRetention), truncated to
// the minute. Raw data older than the retention is gone, so reading it would
// only waste the budget.
func BackfillStart(def slo.SLO, now time.Time, rawRetention time.Duration) (time.Time, error) {
	wl, err := WindowLength(def, now)
	if err != nil {
		return time.Time{}, err
	}
	start := now.Add(-wl - MaxBurnWindow)
	if floor := now.Add(-rawRetention); floor.After(start) {
		start = floor
	}
	return truncMinute(start), nil
}

// backfillProgress remembers when the engine first saw an incomplete
// revision, to log the backfill duration on completion.
type backfillProgress struct {
	seenAt time.Time
	from   time.Time
}

// backfill starts backfills for current revisions without a watermark, then
// advances incomplete revisions chunk by chunk until they reach the live edge
// or the cycle's backfill budget is spent. A chunk that has started always
// finishes; the budget is checked before each chunk.
func (e *Engine) backfill(ctx context.Context, c *cycle) {
	budgetStart := e.clock()

	for _, def := range c.defs {
		key := store.WatermarkKey{SLOID: def.ID, Revision: def.Revision}
		if _, ok := c.wms[key]; ok {
			continue
		}
		start, err := BackfillStart(def, c.now, e.cfg.RawRetention)
		if err != nil {
			e.sloError(c, def, "backfill start", err)
			continue
		}
		wm := store.Watermark{SLOID: def.ID, Revision: def.Revision, ProcessedUntil: start, UpdatedAt: e.version(time.Time{})}
		if err := e.wm.Upsert(ctx, wm); err != nil {
			e.sloError(c, def, "create watermark", err)
			continue
		}
		c.wms[key] = wm
		c.stats.BackfillStarted++
		e.logger.Info("backfill started", sloAttrs(def),
			slog.Time("from", start), slog.Time("until", c.edge))
	}

	for _, def := range c.defs {
		key := store.WatermarkKey{SLOID: def.ID, Revision: def.Revision}
		wm, ok := c.wms[key]
		if !ok || wm.BackfillComplete {
			continue
		}
		if _, seen := e.progress[key]; !seen {
			e.progress[key] = backfillProgress{seenAt: e.clock(), from: wm.ProcessedUntil}
		}
		for !wm.BackfillComplete {
			if wm.ProcessedUntil.Before(c.edge) && e.clock().Sub(budgetStart) >= e.cfg.BackfillBudget {
				c.stats.BudgetExhausted = true
				break
			}
			to := c.edge
			if !wm.ProcessedUntil.Before(c.edge) {
				to = wm.ProcessedUntil // already at the edge (e.g. start inside the delay): just mark complete
			} else if next := truncMinute(wm.ProcessedUntil.Add(e.cfg.BackfillChunk)); next.Before(to) {
				to = next
			}
			n := 0
			if wm.ProcessedUntil.Before(to) {
				var err error
				if n, err = e.comp.Compute(ctx, def, wm.ProcessedUntil, to); err != nil {
					e.sloError(c, def, "backfill chunk", err)
					break
				}
				c.stats.BackfillChunks++
				c.stats.BackfillRows += n
			}
			next, err := e.advance(ctx, wm, to, !to.Before(c.edge))
			if err != nil {
				e.advanceError(c, def, err)
				break
			}
			wm = next
			c.wms[key] = wm
			e.logger.Debug("backfill chunk", sloAttrs(def), slog.Time("until", to), slog.Int("rows", n))
		}
		if wm.BackfillComplete {
			c.stats.BackfillCompleted++
			p := e.progress[key]
			delete(e.progress, key)
			e.logger.Info("backfill complete", sloAttrs(def),
				slog.Time("from", p.from), slog.Time("until", wm.ProcessedUntil),
				slog.String("took", e.clock().Sub(p.seenAt).Round(time.Millisecond).String()))
		}
		if c.stats.BudgetExhausted {
			break
		}
	}

	for _, def := range c.defs {
		if wm, ok := c.wms[store.WatermarkKey{SLOID: def.ID, Revision: def.Revision}]; ok && !wm.BackfillComplete {
			c.stats.BackfillPending++
		}
	}
	e.pruneProgress(c)
}

// pruneProgress forgets revisions that are no longer current (deleted SLOs,
// superseded revisions).
func (e *Engine) pruneProgress(c *cycle) {
	current := make(map[store.WatermarkKey]bool, len(c.defs))
	for _, def := range c.defs {
		current[store.WatermarkKey{SLOID: def.ID, Revision: def.Revision}] = true
	}
	for key := range e.progress {
		if !current[key] {
			delete(e.progress, key)
		}
	}
}
