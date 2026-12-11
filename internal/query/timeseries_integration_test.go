//go:build integration

package query_test

import (
	"context"
	"testing"
	"time"

	"slo-clickhouse/internal/query"
)

// TestTimeseries checks buckets, WITH FILL gaps, rolling sums and budget per
// point against hand-computed values for a 1d / 50% SLO (n = 24 buckets at
// 1h). The clock is 2026-12-11 06:10:30 and the watermark ends at 06:00.
func TestTimeseries(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 6, 10, 30, 0, time.UTC)
	wmEnd := at(11, 6, 0)

	s := f.slo("ts-1d", 1, 0.5, "1d")
	f.watermark(s.ID, 1, wmEnd, true)
	f.rows(s.ID, 1, created,
		row{at(10, 5, 30), 0, 50},   // rolling for points ≤ 04:00 only
		row{at(10, 12, 0), 80, 100}, // rolling for every point
		row{at(11, 0, 30), 9, 10},   // bucket 00:00
		row{at(11, 2, 15), 10, 10},  // bucket 02:00
		row{at(11, 2, 45), 5, 10},   // bucket 02:00
		row{at(11, 6, 0), 0, 1000},  // at the watermark: excluded
		row{at(7, 0, 0), 0, 100000}, // before every rolling frame
	)
	svc := f.service(now)

	type wantPoint struct {
		t                      time.Time
		good, total            uint64
		bucket, rolling, budge *float64
	}
	budget := func(sli float64) *float64 { return ptr(1 - (1-sli)/0.5) }
	want := []wantPoint{
		{at(11, 0, 0), 9, 10, ptr(0.9), ptr(89.0 / 160), budget(89.0 / 160)},
		{at(11, 1, 0), 0, 0, nil, ptr(89.0 / 160), budget(89.0 / 160)}, // gap: filled, rolling continues
		{at(11, 2, 0), 15, 20, ptr(0.75), ptr(104.0 / 180), budget(104.0 / 180)},
		{at(11, 3, 0), 0, 0, nil, ptr(104.0 / 180), budget(104.0 / 180)},
		{at(11, 4, 0), 0, 0, nil, ptr(104.0 / 180), budget(104.0 / 180)},
		{at(11, 5, 0), 0, 0, nil, ptr(104.0 / 130), budget(104.0 / 130)}, // 12-10 05:00 left the window
	}
	check := func(t *testing.T, ts query.Timeseries) {
		t.Helper()
		if len(ts.Points) != len(want) {
			t.Fatalf("points = %d, want %d: %+v", len(ts.Points), len(want), ts.Points)
		}
		for i, w := range want {
			p := ts.Points[i]
			if !p.T.Equal(w.t) || p.Good != w.good || p.Total != w.total ||
				!eqFloat(p.BucketSLI, w.bucket) || !eqFloat(p.RollingSLI, w.rolling) || !eqFloat(p.BudgetRemaining, w.budge) {
				t.Errorf("point %d = {%s %d/%d bucket=%v rolling=%v budget=%v}, want {%s %d/%d bucket=%v rolling=%v budget=%v}",
					i, p.T, p.Good, p.Total, fmtFloat(p.BucketSLI), fmtFloat(p.RollingSLI), fmtFloat(p.BudgetRemaining),
					w.t, w.good, w.total, fmtFloat(w.bucket), fmtFloat(w.rolling), fmtFloat(w.budge))
			}
		}
	}

	t.Run("explicit range and step", func(t *testing.T) {
		ts, err := svc.Timeseries(ctx, s.ID, query.TimeseriesRequest{From: at(11, 0, 0), To: at(11, 6, 0), Step: time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		if ts.Step != "1h" || ts.StepSeconds != 3600 || !ts.From.Equal(at(11, 0, 0)) || !ts.To.Equal(at(11, 6, 0)) ||
			ts.Revision != 1 || ts.Backfilling || ts.DataUntil == nil || !ts.DataUntil.Equal(wmEnd) || ts.Objective != 0.5 {
			t.Errorf("header = %+v", ts)
		}
		check(t, ts)
	})

	t.Run("unaligned from, to capped at watermark", func(t *testing.T) {
		// from 00:30 aligns down to 00:00; to (now + 1d) is clamped to now and
		// capped at the 06:00 watermark.
		ts, err := svc.Timeseries(ctx, s.ID, query.TimeseriesRequest{From: at(11, 0, 30), To: now.Add(24 * time.Hour), Step: time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		if !ts.From.Equal(at(11, 0, 0)) || !ts.To.Equal(wmEnd) {
			t.Errorf("range = %s..%s", ts.From, ts.To)
		}
		check(t, ts)
	})

	t.Run("last point matches summary", func(t *testing.T) {
		// The last 1h point's rolling window is [12-10 06:00, 12-11 06:00),
		// the summary window as of 06:00.
		sum, err := svc.Summary(ctx, s.ID, wmEnd)
		if err != nil {
			t.Fatal(err)
		}
		if sum.Good != 104 || sum.Total != 130 || !eqFloat(sum.SLI, want[5].rolling) || !eqFloat(sum.BudgetRemaining, want[5].budge) {
			t.Errorf("summary = %d/%d sli=%v budget=%v", sum.Good, sum.Total, fmtFloat(sum.SLI), fmtFloat(sum.BudgetRemaining))
		}
	})

	t.Run("default range and automatic step", func(t *testing.T) {
		// [06:00 − 1d, 06:00) → 5m buckets → 288 points.
		ts, err := svc.Timeseries(ctx, s.ID, query.TimeseriesRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if ts.Step != "5m" || !ts.From.Equal(at(10, 6, 0)) || !ts.To.Equal(wmEnd) || len(ts.Points) != 288 {
			t.Fatalf("default: step=%s range=%s..%s points=%d", ts.Step, ts.From, ts.To, len(ts.Points))
		}
		for i, p := range ts.Points {
			if wantT := ts.From.Add(time.Duration(i) * 5 * time.Minute); !p.T.Equal(wantT) {
				t.Fatalf("point %d at %s, want %s (contiguous, ≥ from)", i, p.T, wantT)
			}
			switch p.T {
			case at(11, 2, 15):
				if p.Good != 10 || p.Total != 10 || !eqFloat(p.BucketSLI, ptr(1)) {
					t.Errorf("bucket 02:15 = %+v", p)
				}
			case at(10, 11, 55):
				// Before 12:00 the window holds only 12-10 05:30 (0/50).
				if !eqFloat(p.RollingSLI, ptr(0)) || !eqFloat(p.BudgetRemaining, ptr(-1)) {
					t.Errorf("point 11:55 rolling=%v budget=%v", fmtFloat(p.RollingSLI), fmtFloat(p.BudgetRemaining))
				}
			}
		}
		last := ts.Points[len(ts.Points)-1]
		if !eqFloat(last.RollingSLI, ptr(104.0/130)) {
			t.Errorf("last rolling = %v", fmtFloat(last.RollingSLI))
		}
	})

	t.Run("no data before the first row", func(t *testing.T) {
		// 12-09 00:00..06:00 at 1h: frames cover [12-08 01:00, 12-09 06:00),
		// which holds no rows → every bucket and rolling value is null.
		ts, err := svc.Timeseries(ctx, s.ID, query.TimeseriesRequest{From: at(9, 0, 0), To: at(9, 6, 0), Step: time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		if len(ts.Points) != 6 {
			t.Fatalf("points = %d", len(ts.Points))
		}
		for _, p := range ts.Points {
			if p.Total != 0 || p.BucketSLI != nil || p.RollingSLI != nil || p.BudgetRemaining != nil {
				t.Errorf("empty point = %+v", p)
			}
		}
	})
}
