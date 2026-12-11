//go:build integration

package query_test

import (
	"context"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"slo-clickhouse/internal/chtest"
	"slo-clickhouse/internal/query"
	"slo-clickhouse/internal/slo"
	"slo-clickhouse/internal/store"
)

// fixture writes definitions, watermarks and rollup rows straight into the
// slo tables.
type fixture struct {
	t    *testing.T
	ch   *chtest.ClickHouse
	defs *store.Definitions
	wm   *store.Watermarks
}

func newFixture(t *testing.T) *fixture {
	ch := chtest.Start(t)
	return &fixture{t: t, ch: ch, defs: store.NewDefinitions(ch.App), wm: store.NewWatermarks(ch.App)}
}

var created = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

func (f *fixture) slo(name string, rev uint32, obj float64, window string) slo.SLO {
	f.t.Helper()
	def := slo.SLO{
		ID: uuid.Must(uuid.NewV7()), Revision: rev, Name: name,
		Indicator: slo.Indicator{
			Source: slo.Source{Table: "logs.http_requests", TimestampField: "timestamp"},
			Good:   "status < 500", Total: "1",
		},
		Objective:       slo.Objective{Target: obj},
		TimeWindow:      slo.TimeWindow{Type: slo.TimeWindowRolling, Duration: window},
		BudgetingMethod: slo.BudgetingOccurrences,
		CreatedAt:       created, UpdatedAt: created,
	}
	f.insertDef(def)
	return def
}

func (f *fixture) insertDef(def slo.SLO) {
	f.t.Helper()
	if err := f.defs.Insert(context.Background(), def); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) watermark(id uuid.UUID, rev uint32, until time.Time, complete bool) {
	f.t.Helper()
	err := f.wm.Upsert(context.Background(), store.Watermark{
		SLOID: id, Revision: rev, ProcessedUntil: until, BackfillComplete: complete, UpdatedAt: created,
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

type row struct {
	ts          time.Time
	good, total uint64
}

// rows inserts rollup minutes for one revision with the given computed_at
// (ReplacingMergeTree version: the latest wins under FINAL).
func (f *fixture) rows(id uuid.UUID, rev uint32, computedAt time.Time, rs ...row) {
	f.t.Helper()
	ctx := context.Background()
	b, err := f.ch.App.PrepareBatch(ctx, "INSERT INTO slo.rollup_1m (slo_id, revision, ts, good, total, computed_at)")
	if err != nil {
		f.t.Fatal(err)
	}
	for _, r := range rs {
		if err := b.Append(id, rev, r.ts, r.good, r.total, computedAt); err != nil {
			f.t.Fatal(err)
		}
	}
	if err := b.Send(); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) service(now time.Time) *query.Service {
	return query.NewService(f.defs, f.wm, f.ch.App, query.WithClock(func() time.Time { return now }))
}

func at(day, hour, minute int) time.Time {
	return time.Date(2026, 12, day, hour, minute, 0, 0, time.UTC)
}

func ptr(v float64) *float64 { return &v }

type wantSummary struct {
	revision    uint32
	backfilling bool
	asOf        time.Time
	dataUntil   *time.Time
	good, total uint64
	sli, budget *float64
	burns       map[string]*float64
	status      slo.SummaryStatus
}

func nullBurns() map[string]*float64 {
	return map[string]*float64{"5m": nil, "1h": nil, "6h": nil, "24h": nil}
}

func eqFloat(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return math.Abs(*a-*b) < 1e-9
}

func fmtFloat(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func checkSummary(t *testing.T, name string, got query.Summary, want wantSummary, window time.Duration) {
	t.Helper()
	if got.Revision != want.revision || got.Backfilling != want.backfilling || !got.AsOf.Equal(want.asOf) ||
		!got.WindowStart.Equal(want.asOf.Add(-window)) || got.Good != want.good || got.Total != want.total ||
		got.Status != want.status {
		t.Errorf("%s: got rev=%d backfilling=%v asOf=%s windowStart=%s good=%d total=%d status=%s; want rev=%d backfilling=%v asOf=%s good=%d total=%d status=%s",
			name, got.Revision, got.Backfilling, got.AsOf, got.WindowStart, got.Good, got.Total, got.Status,
			want.revision, want.backfilling, want.asOf, want.good, want.total, want.status)
	}
	if (got.DataUntil == nil) != (want.dataUntil == nil) || (got.DataUntil != nil && !got.DataUntil.Equal(*want.dataUntil)) {
		t.Errorf("%s: dataUntil = %v, want %v", name, got.DataUntil, want.dataUntil)
	}
	if !eqFloat(got.SLI, want.sli) || !eqFloat(got.BudgetRemaining, want.budget) {
		t.Errorf("%s: sli=%v budget=%v, want sli=%v budget=%v", name,
			fmtFloat(got.SLI), fmtFloat(got.BudgetRemaining), fmtFloat(want.sli), fmtFloat(want.budget))
	}
	if len(got.BurnRates) != len(want.burns) {
		t.Errorf("%s: burn rates %v, want keys of %v", name, got.BurnRates, want.burns)
	}
	for k, w := range want.burns {
		g, ok := got.BurnRates[k]
		if !ok || !eqFloat(g, w) {
			t.Errorf("%s: burn %s = %v, want %v", name, k, fmtFloat(g), fmtFloat(w))
		}
	}
}

// TestSummary checks summaries against hand-computed values. The clock is
// 2026-12-11 12:05:30; complete watermarks end at 12:00, so "now" summaries
// are capped at 12:00 (rows at or after the watermark are ignored).
func TestSummary(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 12, 5, 30, 0, time.UTC)
	wmEnd := at(11, 12, 0)
	v1, v2 := created, created.Add(time.Hour)

	// A: 7d / 99%. Window [12-04 12:00, 12-11 12:00).
	a := f.slo("a-7d", 1, 0.99, "7d")
	f.watermark(a.ID, 1, wmEnd, true)
	f.rows(a.ID, 1, v1, row{at(11, 11, 59), 0, 100}) // replaced below (older version)
	f.rows(a.ID, 1, v2,
		row{at(11, 11, 59), 90, 100},  // 5m, 1h, 6h, 24h, window
		row{at(11, 11, 30), 100, 100}, // 1h, 6h, 24h, window
		row{at(11, 8, 0), 50, 100},    // 6h, 24h, window
		row{at(10, 13, 0), 200, 200},  // 24h, window
		row{at(8, 0, 0), 1000, 1000},  // window
		row{at(4, 11, 59), 0, 1000},   // before the window (asOf now), inside it for asOf 11:58
		row{at(11, 12, 0), 0, 500},    // at the watermark: excluded
		row{at(11, 12, 3), 0, 500},    // after the watermark: excluded
	)
	// Another revision of A is never read.
	f.rows(a.ID, 2, v2, row{at(11, 11, 59), 0, 100000})

	// B: 30d / 99.9%, only old data: SLI and budget set, every burn null.
	b := f.slo("b-30d", 1, 0.999, "30d")
	f.watermark(b.ID, 1, wmEnd, true)
	f.rows(b.ID, 1, v1, row{at(1, 0, 0), 999_500, 1_000_000})

	// C: 30d / 99%, budget 10% left → DEGRADING.
	c := f.slo("c-30d-degrading", 1, 0.99, "30d")
	f.watermark(c.ID, 1, wmEnd, true)
	f.rows(c.ID, 1, v1, row{at(11, 11, 0), 9_910, 10_000})

	// D: complete watermark, no rows → NO_DATA.
	d := f.slo("d-no-data", 1, 0.99, "30d")
	f.watermark(d.ID, 1, wmEnd, true)

	// E: indicator edited at 10:00 (rev 2 backfilling) → rev 1 served,
	// capped at its watermark.
	e := f.slo("e-rebackfill", 2, 0.99, "30d")
	rev1End := at(11, 10, 0)
	f.watermark(e.ID, 1, rev1End, true)
	f.watermark(e.ID, 2, at(5, 0, 0), false)
	f.rows(e.ID, 1, v1, row{at(11, 9, 0), 10, 10}, row{at(11, 10, 30), 0, 10})
	f.rows(e.ID, 2, v1, row{at(11, 9, 0), 0, 10})

	// F: created, no watermark yet → backfilling, no data, no dataUntil.
	fs := f.slo("f-new", 1, 0.99, "30d")

	// G: timeslices (no views until Phase 6) → omitted from the list.
	g := f.slo("g-timeslices", 1, 0.99, "30d")
	g.BudgetingMethod = slo.BudgetingTimeslices
	g.Objective.Timeslice = &slo.Timeslice{Target: 0.95, Window: "1m"}
	g.UpdatedAt = created.Add(time.Second)
	f.insertDef(g)

	svc := f.service(now)
	week, month := 7*24*time.Hour, 30*24*time.Hour
	want := map[uuid.UUID]wantSummary{
		a.ID: {
			revision: 1, asOf: wmEnd, dataUntil: &wmEnd, good: 1440, total: 1500,
			sli: ptr(0.96), budget: ptr(1 - 0.04/0.01),
			burns:  map[string]*float64{"5m": ptr(10), "1h": ptr(5), "6h": ptr(20), "24h": ptr(12)},
			status: slo.StatusViolated,
		},
		b.ID: {
			revision: 1, asOf: wmEnd, dataUntil: &wmEnd, good: 999_500, total: 1_000_000,
			sli: ptr(0.9995), budget: ptr(0.5), burns: nullBurns(), status: slo.StatusHealthy,
		},
		c.ID: {
			revision: 1, asOf: wmEnd, dataUntil: &wmEnd, good: 9_910, total: 10_000,
			sli: ptr(0.991), budget: ptr(0.1),
			burns:  map[string]*float64{"5m": nil, "1h": ptr(0.9), "6h": ptr(0.9), "24h": ptr(0.9)},
			status: slo.StatusDegrading,
		},
		d.ID: {revision: 1, asOf: wmEnd, dataUntil: &wmEnd, burns: nullBurns(), status: slo.StatusNoData},
		e.ID: {
			revision: 1, asOf: rev1End, dataUntil: &rev1End, good: 10, total: 10, sli: ptr(1), budget: ptr(1),
			burns:  map[string]*float64{"5m": nil, "1h": ptr(0), "6h": ptr(0), "24h": ptr(0)},
			status: slo.StatusHealthy,
		},
		fs.ID: {revision: 1, backfilling: true, asOf: at(11, 12, 5), burns: nullBurns(), status: slo.StatusNoData},
	}
	windows := map[uuid.UUID]time.Duration{a.ID: week, b.ID: month, c.ID: month, d.ID: month, e.ID: month, fs.ID: month}

	t.Run("single", func(t *testing.T) {
		for id, w := range want {
			// A future asOf is clamped to now, then capped at the watermark.
			for _, asOf := range []time.Time{{}, now.Add(48 * time.Hour)} {
				got, err := svc.Summary(ctx, id, asOf)
				if err != nil {
					t.Fatal(err)
				}
				checkSummary(t, id.String(), got, w, windows[id])
			}
		}
	})

	t.Run("asOf in the past", func(t *testing.T) {
		// 11:58:30 → 11:58. Window [12-04 11:58, 12-11 11:58).
		got, err := svc.Summary(ctx, a.ID, at(11, 11, 58).Add(30*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		checkSummary(t, "a@11:58", got, wantSummary{
			revision: 1, asOf: at(11, 11, 58), dataUntil: &wmEnd, good: 1350, total: 2400,
			sli: ptr(0.5625), budget: ptr(1 - 0.4375/0.01),
			burns:  map[string]*float64{"5m": nil, "1h": ptr(0), "6h": ptr(25), "24h": ptr(12.5)},
			status: slo.StatusViolated,
		}, week)
	})

	t.Run("not supported", func(t *testing.T) {
		if _, err := svc.Summary(ctx, g.ID, time.Time{}); err == nil {
			t.Error("timeslices summary: want error")
		}
	})

	t.Run("batched list matches single", func(t *testing.T) {
		for _, asOf := range []time.Time{{}, at(11, 11, 58), at(11, 9, 30), at(1, 0, 0)} {
			list, err := svc.SummaryAll(ctx, asOf)
			if err != nil {
				t.Fatal(err)
			}
			var ids []uuid.UUID
			for _, item := range list.Items {
				ids = append(ids, item.SLOID)
				single, err := svc.Summary(ctx, item.SLOID, asOf)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(item, single) {
					t.Errorf("asOf %s: batched %+v != single %+v", asOf, item, single)
				}
			}
			// Definition-list order (by name), timeslices SLO omitted.
			if wantIDs := []uuid.UUID{a.ID, b.ID, c.ID, d.ID, e.ID, fs.ID}; !reflect.DeepEqual(ids, wantIDs) {
				t.Errorf("asOf %s: list ids %v, want %v", asOf, ids, wantIDs)
			}
			if asOf.IsZero() {
				for _, item := range list.Items {
					checkSummary(t, "list "+item.SLOID.String(), item, want[item.SLOID], windows[item.SLOID])
				}
			}
		}
	})
}
