package rollup

import (
	"context"
	"time"

	"github.com/google/uuid"

	"slo-clickhouse/internal/slo"
	"slo-clickhouse/internal/store"
)

// ControlStore is the watermark access the API needs (store.Watermarks).
type ControlStore interface {
	Get(ctx context.Context, sloID uuid.UUID, rev uint32) (store.Watermark, bool, error)
	GetAll(ctx context.Context) (map[store.WatermarkKey]store.Watermark, error)
	Reset(ctx context.Context, sloID uuid.UUID, rev uint32, from time.Time) (store.Watermark, error)
}

// Control is the API side of the rollup: rollup status for SLO responses and
// forced backfills. The worker does the work on its next cycle.
type Control struct {
	wm           ControlStore
	rawRetention time.Duration
	now          func() time.Time
}

// NewControl returns the rollup control. now may be nil (time.Now).
func NewControl(wm ControlStore, rawRetention time.Duration, now func() time.Time) *Control {
	if now == nil {
		now = time.Now
	}
	return &Control{wm: wm, rawRetention: rawRetention, now: now}
}

// Status returns the rollup status of each definition's current revision.
func (c *Control) Status(ctx context.Context, defs []slo.SLO) (map[uuid.UUID]slo.RollupStatus, error) {
	out := make(map[uuid.UUID]slo.RollupStatus, len(defs))
	if len(defs) == 1 {
		wm, ok, err := c.wm.Get(ctx, defs[0].ID, defs[0].Revision)
		if err != nil {
			return nil, err
		}
		out[defs[0].ID] = rollupStatus(defs[0], wm, ok)
		return out, nil
	}
	if len(defs) == 0 {
		return out, nil
	}
	all, err := c.wm.GetAll(ctx)
	if err != nil {
		return nil, err
	}
	for _, def := range defs {
		wm, ok := all[store.WatermarkKey{SLOID: def.ID, Revision: def.Revision}]
		out[def.ID] = rollupStatus(def, wm, ok)
	}
	return out, nil
}

// ForceBackfill resets the current revision's watermark to the backfill
// start (backfill_complete = 0). Recomputed minutes replace the existing rows.
func (c *Control) ForceBackfill(ctx context.Context, def slo.SLO) (slo.RollupStatus, error) {
	start, err := BackfillStart(def, c.now().UTC(), c.rawRetention)
	if err != nil {
		return slo.RollupStatus{}, err
	}
	wm, err := c.wm.Reset(ctx, def.ID, def.Revision, start)
	if err != nil {
		return slo.RollupStatus{}, err
	}
	return rollupStatus(def, wm, true), nil
}

func rollupStatus(def slo.SLO, wm store.Watermark, ok bool) slo.RollupStatus {
	st := slo.RollupStatus{Revision: def.Revision}
	if ok {
		t := wm.ProcessedUntil.UTC()
		st.ProcessedUntil = &t
		st.BackfillComplete = wm.BackfillComplete
	}
	return st
}
