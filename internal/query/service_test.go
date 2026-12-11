package query

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"slo-clickhouse/internal/slo"
	"slo-clickhouse/internal/store"
)

// These tests cover the service logic that runs before any ClickHouse query
// (dispatch, defaults, clamping, SLOs without data); the service has no
// connection. The SQL paths are covered by the integration tests.

type fakeDefs struct{ items []slo.SLO }

func (f fakeDefs) Get(_ context.Context, id uuid.UUID) (slo.SLO, error) {
	for _, s := range f.items {
		if s.ID == id {
			return s, nil
		}
	}
	return slo.SLO{}, slo.ErrNotFound
}

func (f fakeDefs) List(context.Context) ([]slo.SLO, error) { return f.items, nil }

type fakeWM map[store.WatermarkKey]store.Watermark

func (f fakeWM) GetAll(context.Context) (map[store.WatermarkKey]store.Watermark, error) {
	return f, nil
}

var (
	svcNow   = time.Date(2026, 12, 11, 17, 17, 42, 0, time.UTC)
	idRoll   = uuid.MustParse("01900000-0000-7000-8000-000000000001")
	idSlices = uuid.MustParse("01900000-0000-7000-8000-000000000002")
	idCal    = uuid.MustParse("01900000-0000-7000-8000-000000000003")
)

func testDefs() fakeDefs {
	return fakeDefs{items: []slo.SLO{
		{ID: idRoll, Revision: 1, Objective: slo.Objective{Target: 0.999},
			TimeWindow: slo.TimeWindow{Type: slo.TimeWindowRolling, Duration: "30d"}, BudgetingMethod: slo.BudgetingOccurrences},
		{ID: idSlices, Revision: 1, Objective: slo.Objective{Target: 0.99, Timeslice: &slo.Timeslice{Target: 0.95, Window: "1m"}},
			TimeWindow: slo.TimeWindow{Type: slo.TimeWindowRolling, Duration: "30d"}, BudgetingMethod: slo.BudgetingTimeslices},
		{ID: idCal, Revision: 1, Objective: slo.Objective{Target: 0.99},
			TimeWindow: slo.TimeWindow{Type: slo.TimeWindowCalendarAligned, Duration: "1M"}, BudgetingMethod: slo.BudgetingOccurrences},
	}}
}

func newTestService() *Service {
	return NewService(testDefs(), fakeWM{}, nil, WithClock(func() time.Time { return svcNow }))
}

func TestServiceNotSupportedYet(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	for _, id := range []uuid.UUID{idSlices, idCal} {
		if _, err := svc.Summary(ctx, id, time.Time{}); !errors.Is(err, ErrNotSupportedYet) {
			t.Errorf("Summary(%s) error = %v, want ErrNotSupportedYet", id, err)
		}
		if _, err := svc.Timeseries(ctx, id, TimeseriesRequest{}); !errors.Is(err, ErrNotSupportedYet) {
			t.Errorf("Timeseries(%s) error = %v, want ErrNotSupportedYet", id, err)
		}
	}
	if _, err := svc.Summary(ctx, uuid.New(), time.Time{}); !errors.Is(err, slo.ErrNotFound) {
		t.Errorf("Summary(unknown) error = %v, want ErrNotFound", err)
	}
}

func TestServiceSummaryWithoutWatermark(t *testing.T) {
	svc := newTestService()
	want := svcNow.Truncate(time.Minute)
	for _, asOf := range []time.Time{{}, svcNow.Add(24 * time.Hour)} {
		s, err := svc.Summary(context.Background(), idRoll, asOf)
		if err != nil {
			t.Fatal(err)
		}
		if !s.AsOf.Equal(want) {
			t.Errorf("asOf %v → effective %s, want now to the minute %s", asOf, s.AsOf, want)
		}
		if !s.WindowStart.Equal(want.Add(-30 * 24 * time.Hour)) {
			t.Errorf("windowStart = %s", s.WindowStart)
		}
		if s.Status != slo.StatusNoData || !s.Backfilling || s.DataUntil != nil || s.SLI != nil || s.BudgetRemaining != nil {
			t.Errorf("summary without data = %+v", s)
		}
		if len(s.BurnRates) != len(BurnWindows) {
			t.Errorf("burn rates = %v, want %d nil entries", s.BurnRates, len(BurnWindows))
		}
		for k, v := range s.BurnRates {
			if v != nil {
				t.Errorf("burn %s = %v, want nil", k, *v)
			}
		}
	}
}

func TestServiceSummaryAllSkipsUnsupported(t *testing.T) {
	svc := newTestService()
	past := time.Date(2026, 12, 1, 8, 30, 15, 0, time.UTC)
	list, err := svc.SummaryAll(context.Background(), past)
	if err != nil {
		t.Fatal(err)
	}
	if !list.AsOf.Equal(past.Truncate(time.Minute)) {
		t.Errorf("list asOf = %s", list.AsOf)
	}
	if len(list.Items) != 1 || list.Items[0].SLOID != idRoll || list.Items[0].Status != slo.StatusNoData {
		t.Errorf("items = %+v, want only the occurrences/rolling SLO with NO_DATA", list.Items)
	}
}

func TestServiceTimeseriesParams(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	var pe *ParamError

	from := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	if _, err := svc.Timeseries(ctx, idRoll, TimeseriesRequest{From: from, To: from}); !errors.As(err, &pe) || pe.Field != "from" {
		t.Errorf("from = to: error = %v, want ParamError on from", err)
	}
	if _, err := svc.Timeseries(ctx, idRoll, TimeseriesRequest{From: svcNow.Add(time.Hour)}); !errors.As(err, &pe) || pe.Field != "from" {
		t.Errorf("future from: error = %v, want ParamError on from", err)
	}
	// Default range is the 30d window: 1m gives 43,200 points.
	if _, err := svc.Timeseries(ctx, idRoll, TimeseriesRequest{Step: time.Minute}); !errors.As(err, &pe) || pe.Field != "step" {
		t.Errorf("1m over 30d: error = %v, want ParamError on step", err)
	}

	ts, err := svc.Timeseries(ctx, idRoll, TimeseriesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	to := svcNow.Truncate(time.Minute)
	if ts.Step != "1h" || ts.StepSeconds != 3600 || !ts.To.Equal(to) || !ts.From.Equal(AlignDown(to.Add(-30*24*time.Hour), time.Hour)) {
		t.Errorf("default range = %s..%s step %s", ts.From, ts.To, ts.Step)
	}
	if ts.Points == nil || len(ts.Points) != 0 || ts.DataUntil != nil || !ts.Backfilling {
		t.Errorf("timeseries without data = %+v", ts)
	}

	// Future to is clamped to now.
	ts, err = svc.Timeseries(ctx, idRoll, TimeseriesRequest{From: to.Add(-time.Hour), To: svcNow.Add(48 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if !ts.To.Equal(to) || ts.Step != "1m" {
		t.Errorf("clamped range = %s..%s step %s", ts.From, ts.To, ts.Step)
	}
}

func TestServiceTimeseriesRangeAfterData(t *testing.T) {
	until := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	wm := fakeWM{{SLOID: idRoll, Revision: 1}: {SLOID: idRoll, Revision: 1, ProcessedUntil: until, BackfillComplete: true}}
	svc := NewService(testDefs(), wm, nil, WithClock(func() time.Time { return svcNow }))
	// [13:00, now) lies after the watermark: no points, no query.
	ts, err := svc.Timeseries(context.Background(), idRoll, TimeseriesRequest{From: until.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if len(ts.Points) != 0 || ts.DataUntil == nil || !ts.DataUntil.Equal(until) || ts.Step != "1m" {
		t.Errorf("range after data = %+v", ts)
	}
}
