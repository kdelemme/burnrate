//go:build integration

package store_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/google/uuid"

	"slo-clickhouse/internal/chtest"
	"slo-clickhouse/internal/slo"
	"slo-clickhouse/internal/store"
)

func definition(name string, at time.Time) slo.SLO {
	return slo.SLO{
		ID:       uuid.Must(uuid.NewV7()),
		Revision: 1,
		Name:     name,
		Indicator: slo.Indicator{
			Source: slo.Source{Table: "logs.http_requests", TimestampField: "timestamp"},
			Filter: "service = 'api'",
			Good:   "status < 500",
			Total:  "1",
		},
		Objective:       slo.Objective{Target: 0.999},
		TimeWindow:      slo.TimeWindow{Type: slo.TimeWindowRolling, Duration: "30d"},
		BudgetingMethod: slo.BudgetingOccurrences,
		CreatedAt:       at,
		UpdatedAt:       at,
	}
}

// rawRows counts physical rows for id (no FINAL), to prove the reads dedupe.
func rawRows(t *testing.T, ch *chtest.ClickHouse, id uuid.UUID) uint64 {
	t.Helper()
	var n uint64
	ctx := clickhouse.Context(context.Background(), clickhouse.WithParameters(clickhouse.Parameters{"id": id.String()}))
	if err := ch.App.QueryRow(ctx, "SELECT count() FROM slo.definitions WHERE id = {id:UUID}").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDefinitionsStore(t *testing.T) {
	ch := chtest.Start(t)
	ctx := context.Background()
	defs := store.NewDefinitions(ch.App)
	t0 := time.Date(2026, 12, 11, 10, 0, 0, 123000000, time.UTC)

	a := definition("b-api availability", t0)
	b := definition("a-checkout", t0)
	b.Indicator.Filter = "" // stored as ''
	for _, s := range []slo.SLO{a, b} {
		if err := defs.Insert(ctx, s); err != nil {
			t.Fatalf("Insert: %v", err)
		}
	}

	t.Run("round trip", func(t *testing.T) {
		got, err := defs.Get(ctx, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		if fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", a) {
			t.Errorf("Get =\n%+v\nwant\n%+v", got, a)
		}
		gotB, _ := defs.Get(ctx, b.ID)
		if gotB.Indicator.Filter != "" || gotB.Objective.Timeslice != nil {
			t.Errorf("b = %+v", gotB)
		}
	})

	t.Run("nullable timeslice columns", func(t *testing.T) {
		// The store does not validate; timeslice SLOs arrive in Phase 6.
		ts := definition("timeslices", t0)
		ts.BudgetingMethod = slo.BudgetingTimeslices
		ts.TimeWindow = slo.TimeWindow{Type: slo.TimeWindowCalendarAligned, Duration: "1M"}
		ts.Objective.Timeslice = &slo.Timeslice{Target: 0.95, Window: "5m"}
		if err := defs.Insert(ctx, ts); err != nil {
			t.Fatal(err)
		}
		got, err := defs.Get(ctx, ts.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Objective.Timeslice == nil || *got.Objective.Timeslice != *ts.Objective.Timeslice ||
			got.TimeWindow != ts.TimeWindow || got.BudgetingMethod != slo.BudgetingTimeslices {
			t.Errorf("Get = %+v", got)
		}
		var sec uint32
		qctx := clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"id": ts.ID.String()}))
		if err := ch.App.QueryRow(qctx,
			"SELECT assumeNotNull(timeslice_window_sec) FROM slo.definitions FINAL WHERE id = {id:UUID}").Scan(&sec); err != nil || sec != 300 {
			t.Errorf("timeslice_window_sec = %d, %v; want 300", sec, err)
		}
		if err := defs.SoftDelete(ctx, ts.ID, t0.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("repeated updates read as one latest row", func(t *testing.T) {
		cur := a
		for i := 1; i <= 3; i++ {
			cur.Objective.Target = 0.99 + float64(i)/1000
			cur.Name = fmt.Sprintf("b-api availability v%d", i)
			cur.Revision = uint32(i)
			cur.UpdatedAt = t0.Add(time.Duration(i) * time.Second)
			if err := defs.Update(ctx, cur); err != nil {
				t.Fatalf("Update %d: %v", i, err)
			}
		}
		if n := rawRows(t, ch, a.ID); n < 2 {
			t.Logf("physical rows = %d (already merged)", n)
		}
		got, err := defs.Get(ctx, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Name != "b-api availability v3" || got.Revision != 3 || got.Objective.Target != 0.993 ||
			!got.UpdatedAt.Equal(cur.UpdatedAt) || !got.CreatedAt.Equal(t0) {
			t.Errorf("Get after updates = %+v", got)
		}
		list, err := defs.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 2 {
			t.Fatalf("List = %d items, want 2: %+v", len(list), list)
		}
		if list[0].ID != b.ID || list[1].ID != a.ID || list[1].Revision != 3 {
			t.Errorf("List order/content = %+v", list)
		}
	})

	t.Run("older version written later loses", func(t *testing.T) {
		stale := a
		stale.Name = "stale"
		stale.UpdatedAt = t0.Add(500 * time.Millisecond)
		if err := defs.Update(ctx, stale); err != nil {
			t.Fatal(err)
		}
		got, _ := defs.Get(ctx, a.ID)
		if got.Name != "b-api availability v3" {
			t.Errorf("Get = %q, want the highest updated_at to win", got.Name)
		}
	})

	t.Run("soft delete hides from Get and List", func(t *testing.T) {
		if err := defs.SoftDelete(ctx, a.ID, t0.Add(10*time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := defs.Get(ctx, a.ID); !errors.Is(err, slo.ErrNotFound) {
			t.Errorf("Get after delete: %v, want ErrNotFound", err)
		}
		list, err := defs.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 1 || list[0].ID != b.ID {
			t.Errorf("List after delete = %+v", list)
		}
		// The tombstone is a full copy of the latest row.
		var name string
		var deleted uint8
		qctx := clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"id": a.ID.String()}))
		if err := ch.App.QueryRow(qctx, `SELECT name, is_deleted FROM slo.definitions
			WHERE id = {id:UUID} ORDER BY updated_at DESC LIMIT 1`).Scan(&name, &deleted); err != nil {
			t.Fatal(err)
		}
		if name != "b-api availability v3" || deleted != 1 {
			t.Errorf("tombstone = %q deleted=%d", name, deleted)
		}
		// Deleting again, or deleting an unknown id, is a no-op.
		if err := defs.SoftDelete(ctx, a.ID, t0.Add(11*time.Second)); err != nil {
			t.Fatal(err)
		}
		if err := defs.SoftDelete(ctx, uuid.New(), t0); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("deleted stays deleted after merges", func(t *testing.T) {
		if err := ch.Admin.Exec(ctx, "OPTIMIZE TABLE slo.definitions FINAL"); err != nil {
			t.Fatal(err)
		}
		if _, err := defs.Get(ctx, a.ID); !errors.Is(err, slo.ErrNotFound) {
			t.Errorf("Get after merge: %v, want ErrNotFound", err)
		}
		if got, err := defs.Get(ctx, b.ID); err != nil || got.Name != "a-checkout" {
			t.Errorf("Get(b) after merge = %+v, %v", got, err)
		}
	})

	t.Run("unknown id", func(t *testing.T) {
		if _, err := defs.Get(ctx, uuid.New()); !errors.Is(err, slo.ErrNotFound) {
			t.Errorf("Get(unknown) = %v, want ErrNotFound", err)
		}
	})
}
