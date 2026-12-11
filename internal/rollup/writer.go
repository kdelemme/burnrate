package rollup

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"slo-clickhouse/internal/slo"
)

// FragmentValidator re-validates indicator fragments against ClickHouse
// (sqlguard.Guard).
type FragmentValidator interface {
	ValidateFragment(ctx context.Context, table, expr string) error
}

// Writer computes rollup rows for a time range: SELECT on the reader
// connection, batch INSERT into slo.rollup_1m on the app connection.
type Writer struct {
	reader     driver.Conn
	app        driver.Conn
	allowedDBs []string
	guard      FragmentValidator
	now        func() time.Time

	mu        sync.Mutex
	validated map[[2]string]bool // (table, fragment) pairs the guard accepted
}

// NewWriter returns a rollup writer. guard may be nil to skip the
// ClickHouse-backed fragment re-validation (BuildSelect's lexical and
// identifier checks always run).
func NewWriter(reader, app driver.Conn, allowedDBs []string, guard FragmentValidator, now func() time.Time) *Writer {
	if now == nil {
		now = time.Now
	}
	return &Writer{
		reader: reader, app: app, allowedDBs: slices.Clone(allowedDBs), guard: guard, now: now,
		validated: map[[2]string]bool{},
	}
}

// Compute rolls up def's current revision over [from, to) and returns the
// number of minute rows written. Minutes without matching events are not
// written. Recomputing a range replaces earlier rows (ReplacingMergeTree on
// computed_at; readers use FINAL).
func (w *Writer) Compute(ctx context.Context, def slo.SLO, from, to time.Time) (int, error) {
	q, err := BuildSelect(def, w.allowedDBs)
	if err != nil {
		return 0, err
	}
	if err := w.revalidate(ctx, def); err != nil {
		return 0, err
	}

	qctx := clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{
		ParamFrom: ParamTime(from),
		ParamTo:   ParamTime(to),
	}))
	rows, err := w.reader.Query(qctx, q)
	if err != nil {
		return 0, fmt.Errorf("rollup: select %s/%d [%s, %s): %w", def.ID, def.Revision, ParamTime(from), ParamTime(to), err)
	}
	defer func() { _ = rows.Close() }()

	type minute struct {
		ts          time.Time
		good, total uint64
	}
	var out []minute
	for rows.Next() {
		var m minute
		if err := rows.Scan(&m.ts, &m.good, &m.total); err != nil {
			return 0, fmt.Errorf("rollup: scan %s/%d: %w", def.ID, def.Revision, err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("rollup: select %s/%d: %w", def.ID, def.Revision, err)
	}
	if len(out) == 0 {
		return 0, nil
	}

	batch, err := w.app.PrepareBatch(ctx, "INSERT INTO slo.rollup_1m (slo_id, revision, ts, good, total, computed_at)")
	if err != nil {
		return 0, fmt.Errorf("rollup: prepare insert: %w", err)
	}
	defer func() { _ = batch.Abort() }()
	computedAt := w.now().UTC().Truncate(time.Millisecond)
	for _, m := range out {
		if err := batch.Append(def.ID, def.Revision, m.ts.UTC(), m.good, m.total, computedAt); err != nil {
			return 0, fmt.Errorf("rollup: append %s/%d: %w", def.ID, def.Revision, err)
		}
	}
	if err := batch.Send(); err != nil {
		return 0, fmt.Errorf("rollup: insert %s/%d: %w", def.ID, def.Revision, err)
	}
	return len(out), nil
}

// revalidate runs the guard's fragment checks once per (table, fragment) for
// the life of the process, so a restart picks up guard changes without
// re-running EXPLAIN for every SLO every minute.
func (w *Writer) revalidate(ctx context.Context, def slo.SLO) error {
	if w.guard == nil {
		return nil
	}
	table := def.Indicator.Source.Table
	for _, f := range []string{def.Indicator.Filter, def.Indicator.Good, def.Indicator.Total} {
		if f == "" {
			continue
		}
		key := [2]string{table, f}
		w.mu.Lock()
		ok := w.validated[key]
		w.mu.Unlock()
		if ok {
			continue
		}
		if err := w.guard.ValidateFragment(ctx, table, f); err != nil {
			return fmt.Errorf("rollup: fragment %q of %s: %w", f, def.ID, err)
		}
		w.mu.Lock()
		w.validated[key] = true
		w.mu.Unlock()
	}
	return nil
}
