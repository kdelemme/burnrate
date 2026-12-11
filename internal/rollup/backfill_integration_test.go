//go:build integration

package rollup_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/google/uuid"

	"slo-clickhouse/internal/chtest"
	"slo-clickhouse/internal/rollup"
	"slo-clickhouse/internal/slo"
	"slo-clickhouse/internal/sqlguard"
	"slo-clickhouse/internal/store"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

type minute struct{ good, total uint64 }

// seed inserts one row every step from `from` for n rows: services rotate
// api/checkout/search, ~6% 503s and ~20% 404s, with sub-second offsets.
func seed(t *testing.T, ch *chtest.ClickHouse, from time.Time, step time.Duration, n int) {
	t.Helper()
	ctx := clickhouse.Context(context.Background(), clickhouse.WithParameters(clickhouse.Parameters{
		"from": from.UTC().Format("2006-01-02 15:04:05.000"),
		"step": fmt.Sprint(step.Milliseconds()),
		"n":    fmt.Sprint(n),
	}))
	err := ch.Admin.Exec(ctx, `INSERT INTO logs.http_requests (timestamp, service, route, method, status, duration_ms)
SELECT toDateTime64({from:String}, 3, 'UTC') + toIntervalMillisecond(number * {step:UInt64} + number % 7),
	['api', 'checkout', 'search'][number % 3 + 1], '/v1/x', 'GET',
	multiIf(number % 17 = 0, 503, number % 5 = 0, 404, 200), number % 900
FROM numbers({n:UInt64})`)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
}

// rollupMinutes reads the rollup of one revision with FINAL.
func rollupMinutes(t *testing.T, ch *chtest.ClickHouse, id uuid.UUID, rev uint32) map[time.Time]minute {
	t.Helper()
	ctx := clickhouse.Context(context.Background(), clickhouse.WithParameters(clickhouse.Parameters{
		"id": id.String(), "rev": fmt.Sprint(rev),
	}))
	return scanMinutes(ctx, t, ch, `SELECT ts, good, total FROM slo.rollup_1m FINAL
WHERE slo_id = {id:UUID} AND revision = {rev:UInt32}`)
}

// rawMinutes is the reference: a direct per-minute countIf/count over the
// source rows of service 'api' in [from, to).
func rawMinutes(t *testing.T, ch *chtest.ClickHouse, good string, from, to time.Time) map[time.Time]minute {
	t.Helper()
	ctx := clickhouse.Context(context.Background(), clickhouse.WithParameters(clickhouse.Parameters{
		"from": rollup.ParamTime(from), "to": rollup.ParamTime(to),
	}))
	return scanMinutes(ctx, t, ch, `SELECT toStartOfMinute(timestamp) AS m, countIf(`+good+`), count()
FROM logs.http_requests
WHERE timestamp >= {from:DateTime('UTC')} AND timestamp < {to:DateTime('UTC')} AND service = 'api'
GROUP BY m`)
}

func scanMinutes(ctx context.Context, t *testing.T, ch *chtest.ClickHouse, q string) map[time.Time]minute {
	t.Helper()
	rows, err := ch.Admin.Query(ctx, q)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[time.Time]minute{}
	for rows.Next() {
		var ts time.Time
		var m minute
		if err := rows.Scan(&ts, &m.good, &m.total); err != nil {
			t.Fatal(err)
		}
		out[ts.UTC()] = m
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func assertMatchesRaw(t *testing.T, ch *chtest.ClickHouse, def slo.SLO, from, to time.Time) {
	t.Helper()
	got := rollupMinutes(t, ch, def.ID, def.Revision)
	want := rawMinutes(t, ch, def.Indicator.Good, from, to)
	if len(want) == 0 {
		t.Fatal("reference query returned no rows; seed broken")
	}
	var gotSum, wantSum minute
	for ts, w := range want {
		if g := got[ts]; g != w {
			t.Errorf("rev %d minute %s: rollup %+v, raw %+v", def.Revision, ts, g, w)
		}
		wantSum.good += w.good
		wantSum.total += w.total
	}
	for ts, g := range got {
		if _, ok := want[ts]; !ok {
			t.Errorf("rev %d: unexpected rollup minute %s %+v", def.Revision, ts, g)
		}
		gotSum.good += g.good
		gotSum.total += g.total
	}
	if gotSum != wantSum {
		t.Errorf("rev %d totals: rollup %+v, raw %+v", def.Revision, gotSum, wantSum)
	}
	t.Logf("rev %d: %d minutes, good/total %d/%d", def.Revision, len(got), gotSum.good, gotSum.total)
}

func TestRollupEngine(t *testing.T) {
	ch := chtest.Start(t)
	ctx := context.Background()

	// "now" is recent (source rows have a 40-day TTL) and minute-unaligned.
	now := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour).Add(30 * time.Second)
	clk := &clock{t: now}
	// 50h of history up to 10 minutes past now, one row every 10s.
	seed(t, ch, now.Add(-50*time.Hour), 10*time.Second, 50*360+60)

	defs := store.NewDefinitions(ch.App)
	wms := store.NewWatermarks(ch.App)
	def := slo.SLO{
		ID: uuid.Must(uuid.NewV7()), Revision: 1, Name: "API availability",
		Indicator: slo.Indicator{
			Source: slo.Source{Table: "logs.http_requests", TimestampField: "timestamp"},
			Filter: "service = 'api'", Good: "status < 500", Total: "1",
		},
		Objective:       slo.Objective{Target: 0.999},
		TimeWindow:      slo.TimeWindow{Type: slo.TimeWindowRolling, Duration: "1d"},
		BudgetingMethod: slo.BudgetingOccurrences,
		CreatedAt:       now, UpdatedAt: now,
	}
	if err := defs.Insert(ctx, def); err != nil {
		t.Fatal(err)
	}

	logs := []string{"logs"}
	writer := rollup.NewWriter(ch.Reader, ch.App, logs, sqlguard.New(ch.Reader, logs), clk.Now)
	engine := rollup.NewEngine(defs, wms, writer, rollup.Config{
		Delay: time.Minute, Overlap: 5 * time.Minute,
		BackfillChunk: 6 * time.Hour, BackfillBudget: time.Hour, RawRetention: 35 * 24 * time.Hour,
	}, rollup.WithClock(clk.Now), rollup.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))

	cycle := func(at time.Time) rollup.Stats {
		t.Helper()
		clk.Set(at)
		st, err := engine.RunCycle(ctx, at)
		if err != nil {
			t.Fatalf("RunCycle: %v", err)
		}
		if st.Errors != 0 {
			t.Fatalf("cycle errors: %+v", st)
		}
		return st
	}
	watermark := func(rev uint32) store.Watermark {
		t.Helper()
		wm, ok, err := wms.Get(ctx, def.ID, rev)
		if err != nil || !ok {
			t.Fatalf("watermark rev %d: ok=%v err=%v", rev, ok, err)
		}
		return wm
	}

	start, err := rollup.BackfillStart(def, now, 35*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	edge := now.Add(-time.Minute).Truncate(time.Minute)

	t.Run("backfill matches raw counts", func(t *testing.T) {
		st := cycle(now)
		if st.BackfillStarted != 1 || st.BackfillCompleted != 1 || st.BackfillChunks != 8 {
			t.Errorf("stats = %+v", st)
		}
		if wm := watermark(1); !wm.BackfillComplete || !wm.ProcessedUntil.Equal(edge) {
			t.Errorf("watermark = %+v, want complete at %s", wm, edge)
		}
		assertMatchesRaw(t, ch, def, start, edge)
	})

	t.Run("overlapping live increments do not double count", func(t *testing.T) {
		// Late rows land inside the overlap of the next cycles.
		seed(t, ch, edge.Add(-3*time.Minute), 3*time.Second, 40)
		for i := 1; i <= 2; i++ {
			st := cycle(now.Add(time.Duration(i) * time.Minute))
			if st.LiveSLOs != 1 || st.BackfillChunks != 0 {
				t.Errorf("cycle %d stats = %+v", i, st)
			}
		}
		edge = edge.Add(2 * time.Minute)
		if wm := watermark(1); !wm.ProcessedUntil.Equal(edge) {
			t.Errorf("watermark = %+v, want %s", wm, edge)
		}
		assertMatchesRaw(t, ch, def, start, edge)

		var physical, final uint64
		qctx := clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"id": def.ID.String()}))
		_ = ch.Admin.QueryRow(qctx, "SELECT count() FROM slo.rollup_1m WHERE slo_id = {id:UUID}").Scan(&physical)
		_ = ch.Admin.QueryRow(qctx, "SELECT count() FROM slo.rollup_1m FINAL WHERE slo_id = {id:UUID}").Scan(&final)
		t.Logf("rollup rows: %d physical, %d with FINAL", physical, final)
		if physical < final {
			t.Errorf("physical %d < final %d", physical, final)
		}
	})

	rev1Edge := edge
	def2 := def
	t.Run("indicator change backfills revision 2 independently", func(t *testing.T) {
		def2.Revision = 2
		def2.Indicator.Good = "status < 400"
		def2.UpdatedAt = now.Add(time.Hour)
		if err := defs.Update(ctx, def2); err != nil {
			t.Fatal(err)
		}
		at := now.Add(3 * time.Minute)
		st := cycle(at)
		if st.BackfillStarted != 1 || st.BackfillCompleted != 1 || st.LiveSLOs != 0 {
			t.Errorf("stats = %+v", st)
		}
		edge = at.Add(-time.Minute).Truncate(time.Minute)
		start2, _ := rollup.BackfillStart(def2, at, 35*24*time.Hour)
		if wm := watermark(2); !wm.BackfillComplete || !wm.ProcessedUntil.Equal(edge) {
			t.Errorf("rev 2 watermark = %+v", wm)
		}
		assertMatchesRaw(t, ch, def2, start2, edge)
		// Revision 1 is no longer processed but its rows remain.
		if wm := watermark(1); !wm.ProcessedUntil.Equal(rev1Edge) {
			t.Errorf("rev 1 watermark moved: %+v", wm)
		}
		assertMatchesRaw(t, ch, def, start, rev1Edge)
	})

	t.Run("forced backfill recomputes without double counting", func(t *testing.T) {
		control := rollup.NewControl(wms, 35*24*time.Hour, clk.Now)
		at := now.Add(4 * time.Minute)
		clk.Set(at)
		st, err := control.ForceBackfill(ctx, def2)
		if err != nil {
			t.Fatal(err)
		}
		if st.BackfillComplete || st.Revision != 2 {
			t.Errorf("ForceBackfill = %+v", st)
		}
		status, err := control.Status(ctx, []slo.SLO{def2})
		if err != nil || status[def2.ID].BackfillComplete {
			t.Errorf("Status after reset = %+v, %v", status, err)
		}
		stats := cycle(at)
		if stats.BackfillCompleted != 1 || stats.BackfillChunks == 0 {
			t.Errorf("stats = %+v", stats)
		}
		edge = at.Add(-time.Minute).Truncate(time.Minute)
		start2, _ := rollup.BackfillStart(def2, now.Add(3*time.Minute), 35*24*time.Hour)
		assertMatchesRaw(t, ch, def2, start2, edge)
	})

	t.Run("deleted SLOs are not processed", func(t *testing.T) {
		if err := defs.SoftDelete(ctx, def.ID, now.Add(2*time.Hour)); err != nil {
			t.Fatal(err)
		}
		before := watermark(2)
		st := cycle(now.Add(10 * time.Minute))
		if st.SLOs != 0 || st.LiveSLOs != 0 || st.BackfillStarted != 0 {
			t.Errorf("stats = %+v", st)
		}
		if after := watermark(2); after != before {
			t.Errorf("watermark changed after delete: %+v → %+v", before, after)
		}
	})
}

func TestWriterRejectsInvalidStoredDefinitions(t *testing.T) {
	ch := chtest.Start(t)
	logs := []string{"logs"}
	w := rollup.NewWriter(ch.Reader, ch.App, logs, sqlguard.New(ch.Reader, logs), nil)
	def := slo.SLO{
		ID: uuid.Must(uuid.NewV7()), Revision: 1,
		Indicator: slo.Indicator{
			Source: slo.Source{Table: "logs.http_requests", TimestampField: "timestamp"},
			Good:   "status IN (SELECT status FROM logs.http_requests)", Total: "1",
		},
		TimeWindow: slo.TimeWindow{Type: slo.TimeWindowRolling, Duration: "1d"},
	}
	now := time.Now().UTC().Truncate(time.Minute)
	if _, err := w.Compute(context.Background(), def, now.Add(-time.Hour), now); err == nil {
		t.Fatal("Compute accepted a subquery fragment")
	} else if _, ok := sqlguard.AsError(err); !ok {
		t.Errorf("err = %v, want a guard error", err)
	}
}
