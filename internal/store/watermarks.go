package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
)

// Watermark is the rollup progress of one SLO revision (slo.rollup_watermark).
// Minutes in [backfill start, ProcessedUntil) are rolled up.
type Watermark struct {
	SLOID    uuid.UUID
	Revision uint32
	// ProcessedUntil is the exclusive end of the rolled-up range, minute-aligned.
	ProcessedUntil time.Time
	// BackfillComplete is set once the backfill reached the live edge; from
	// then on the revision is maintained by live increments and can be served.
	BackfillComplete bool
	// UpdatedAt is the ReplacingMergeTree version; the latest row wins.
	UpdatedAt time.Time
}

// Key returns the watermark's (SLO, revision) key.
func (w Watermark) Key() WatermarkKey {
	return WatermarkKey{SLOID: w.SLOID, Revision: w.Revision}
}

// WatermarkKey identifies the watermark of one SLO revision.
type WatermarkKey struct {
	SLOID    uuid.UUID
	Revision uint32
}

// Watermarks stores rollup watermarks in slo.rollup_watermark. It uses the
// app connection (slo_app).
type Watermarks struct {
	conn driver.Conn
	now  func() time.Time
}

// NewWatermarks returns a watermark store over the app connection.
func NewWatermarks(conn driver.Conn) *Watermarks {
	return &Watermarks{conn: conn, now: time.Now}
}

const selectWatermarks = `SELECT slo_id, revision, processed_until, backfill_complete, updated_at
FROM slo.rollup_watermark FINAL`

// Get returns the watermark of one SLO revision; ok is false when the revision
// has none yet.
func (w *Watermarks) Get(ctx context.Context, sloID uuid.UUID, rev uint32) (wm Watermark, ok bool, err error) {
	ctx = clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{
		"id":  sloID.String(),
		"rev": fmt.Sprint(rev),
	}))
	out, err := w.query(ctx, selectWatermarks+" WHERE slo_id = {id:UUID} AND revision = {rev:UInt32}")
	if err != nil {
		return Watermark{}, false, err
	}
	switch len(out) {
	case 0:
		return Watermark{}, false, nil
	case 1:
		return out[0], true, nil
	}
	return Watermark{}, false, fmt.Errorf("store: %d rows for watermark %s/%d (FINAL missing?)", len(out), sloID, rev)
}

// GetAll returns every watermark, all revisions included, keyed by
// (SLO, revision). Callers pick the revisions they need.
func (w *Watermarks) GetAll(ctx context.Context) (map[WatermarkKey]Watermark, error) {
	out, err := w.query(ctx, selectWatermarks)
	if err != nil {
		return nil, err
	}
	m := make(map[WatermarkKey]Watermark, len(out))
	for _, wm := range out {
		if _, dup := m[wm.Key()]; dup {
			return nil, fmt.Errorf("store: duplicate watermark %s/%d (FINAL missing?)", wm.SLOID, wm.Revision)
		}
		m[wm.Key()] = wm
	}
	return m, nil
}

// Upsert writes a new version of a watermark. wm.UpdatedAt must be later than
// the stored version's, or the write may lose the FINAL dedup.
func (w *Watermarks) Upsert(ctx context.Context, wm Watermark) error {
	if wm.SLOID == uuid.Nil {
		return errors.New("store: watermark without slo id")
	}
	batch, err := w.conn.PrepareBatch(ctx,
		"INSERT INTO slo.rollup_watermark (slo_id, revision, processed_until, backfill_complete, updated_at)")
	if err != nil {
		return fmt.Errorf("store: prepare watermark insert: %w", err)
	}
	defer func() { _ = batch.Abort() }()
	var complete uint8
	if wm.BackfillComplete {
		complete = 1
	}
	if err := batch.Append(wm.SLOID, wm.Revision, wm.ProcessedUntil.UTC(), complete, wm.UpdatedAt.UTC()); err != nil {
		return fmt.Errorf("store: append watermark %s/%d: %w", wm.SLOID, wm.Revision, err)
	}
	if err := batch.Send(); err != nil {
		return fmt.Errorf("store: insert watermark %s/%d: %w", wm.SLOID, wm.Revision, err)
	}
	return nil
}

// Reset restarts the backfill of one SLO revision from `from`
// (backfill_complete = 0). The worker recomputes [from, now - delay) over the
// next cycles; recomputed minutes replace the old rollup rows. It returns the
// written watermark.
func (w *Watermarks) Reset(ctx context.Context, sloID uuid.UUID, rev uint32, from time.Time) (Watermark, error) {
	prev, ok, err := w.Get(ctx, sloID, rev)
	if err != nil {
		return Watermark{}, err
	}
	at := w.now().UTC().Truncate(time.Millisecond)
	if ok && !at.After(prev.UpdatedAt) {
		at = prev.UpdatedAt.Add(time.Millisecond)
	}
	wm := Watermark{
		SLOID: sloID, Revision: rev,
		ProcessedUntil: from.UTC().Truncate(time.Second),
		UpdatedAt:      at,
	}
	return wm, w.Upsert(ctx, wm)
}

func (w *Watermarks) query(ctx context.Context, q string) ([]Watermark, error) {
	rows, err := w.conn.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("store: query watermarks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Watermark
	for rows.Next() {
		var (
			wm       Watermark
			complete uint8
		)
		if err := rows.Scan(&wm.SLOID, &wm.Revision, &wm.ProcessedUntil, &complete, &wm.UpdatedAt); err != nil {
			return nil, fmt.Errorf("store: scan watermark: %w", err)
		}
		wm.BackfillComplete = complete == 1
		wm.ProcessedUntil, wm.UpdatedAt = wm.ProcessedUntil.UTC(), wm.UpdatedAt.UTC()
		out = append(out, wm)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read watermarks: %w", err)
	}
	return out, nil
}
