package rollup

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"slo-clickhouse/internal/slo"
	"slo-clickhouse/internal/store"
)

type fakeControlStore struct {
	*fakeWM
	resets []store.Watermark
}

func (f *fakeControlStore) Reset(_ context.Context, id uuid.UUID, rev uint32, from time.Time) (store.Watermark, error) {
	wm := store.Watermark{SLOID: id, Revision: rev, ProcessedUntil: from, UpdatedAt: t0}
	f.set(wm)
	f.resets = append(f.resets, wm)
	return wm, nil
}

func TestControl(t *testing.T) {
	a, b := testSLO(1, "30d"), testSLO(2, "7d")
	b.Revision = 2
	fs := &fakeControlStore{fakeWM: newFakeWM()}
	until := time.Date(2026, 12, 11, 11, 59, 0, 0, time.UTC)
	fs.set(store.Watermark{SLOID: a.ID, Revision: 1, ProcessedUntil: until, BackfillComplete: true, UpdatedAt: t0})
	fs.set(store.Watermark{SLOID: b.ID, Revision: 1, ProcessedUntil: until, BackfillComplete: true, UpdatedAt: t0})
	c := NewControl(fs, 35*24*time.Hour, func() time.Time { return t0 })
	ctx := context.Background()

	for _, defs := range [][]slo.SLO{{a}, {a, b}} {
		st, err := c.Status(ctx, defs)
		if err != nil {
			t.Fatal(err)
		}
		if got := st[a.ID]; got.Revision != 1 || !got.BackfillComplete || got.ProcessedUntil == nil || !got.ProcessedUntil.Equal(until) {
			t.Errorf("status(a) = %+v", got)
		}
		if len(defs) == 2 {
			// b's current revision 2 has no watermark yet; revision 1's does not count.
			if got := st[b.ID]; got.Revision != 2 || got.BackfillComplete || got.ProcessedUntil != nil {
				t.Errorf("status(b) = %+v", got)
			}
		}
	}
	if st, err := c.Status(ctx, nil); err != nil || len(st) != 0 {
		t.Errorf("Status(nil) = %v, %v", st, err)
	}

	st, err := c.ForceBackfill(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	wantFrom := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	if st.BackfillComplete || st.ProcessedUntil == nil || !st.ProcessedUntil.Equal(wantFrom) ||
		len(fs.resets) != 1 || fs.resets[0].Revision != 1 {
		t.Errorf("ForceBackfill = %+v, resets %+v", st, fs.resets)
	}
}
