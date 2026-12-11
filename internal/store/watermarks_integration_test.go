//go:build integration

package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"slo-clickhouse/internal/chtest"
	"slo-clickhouse/internal/store"
)

func TestWatermarksStore(t *testing.T) {
	ch := chtest.Start(t)
	ctx := context.Background()
	wms := store.NewWatermarks(ch.App)
	t0 := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	a, b := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())

	if _, ok, err := wms.Get(ctx, a, 1); err != nil || ok {
		t.Fatalf("Get(missing) = ok %v, %v; want not found", ok, err)
	}

	// Three versions of a/1: the latest updated_at wins under FINAL.
	for i := 1; i <= 3; i++ {
		wm := store.Watermark{
			SLOID: a, Revision: 1,
			ProcessedUntil:   t0.Add(time.Duration(i) * time.Minute),
			BackfillComplete: i == 3,
			UpdatedAt:        t0.Add(time.Duration(i) * time.Second),
		}
		if err := wms.Upsert(ctx, wm); err != nil {
			t.Fatalf("Upsert %d: %v", i, err)
		}
	}
	for _, wm := range []store.Watermark{
		{SLOID: a, Revision: 2, ProcessedUntil: t0.Add(-time.Hour), UpdatedAt: t0},
		{SLOID: b, Revision: 1, ProcessedUntil: t0, BackfillComplete: true, UpdatedAt: t0},
	} {
		if err := wms.Upsert(ctx, wm); err != nil {
			t.Fatal(err)
		}
	}

	got, ok, err := wms.Get(ctx, a, 1)
	if err != nil || !ok {
		t.Fatalf("Get = %v, %v", ok, err)
	}
	want := store.Watermark{SLOID: a, Revision: 1, ProcessedUntil: t0.Add(3 * time.Minute),
		BackfillComplete: true, UpdatedAt: t0.Add(3 * time.Second)}
	if got != want {
		t.Errorf("Get =\n%+v\nwant\n%+v", got, want)
	}

	all, err := wms.GetAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("GetAll = %d entries, want 3: %+v", len(all), all)
	}
	if all[store.WatermarkKey{SLOID: a, Revision: 1}] != want {
		t.Errorf("GetAll[a/1] = %+v", all[store.WatermarkKey{SLOID: a, Revision: 1}])
	}
	if wm := all[store.WatermarkKey{SLOID: a, Revision: 2}]; wm.BackfillComplete || !wm.ProcessedUntil.Equal(t0.Add(-time.Hour)) {
		t.Errorf("GetAll[a/2] = %+v", wm)
	}

	// Reset rewinds the watermark and clears the completion flag, with a
	// version newer than the stored one even if the clock is behind.
	reset, err := wms.Reset(ctx, a, 1, t0.Add(-48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got, _, err = wms.Get(ctx, a, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got != reset || got.BackfillComplete || !got.ProcessedUntil.Equal(t0.Add(-48*time.Hour)) ||
		!got.UpdatedAt.After(want.UpdatedAt) {
		t.Errorf("after Reset: Get = %+v, Reset returned %+v", got, reset)
	}
}
