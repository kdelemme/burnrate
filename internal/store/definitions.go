// Package store persists SLO manager records in the ClickHouse slo database.
//
// Mutable tables are ReplacingMergeTree(version[, is_deleted]): every write
// appends a full row with a newer version, and every read uses FINAL and
// filters is_deleted = 0 explicitly (FINAL's handling of deleted rows depends
// on server version and settings).
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"

	"slo-clickhouse/internal/slo"
)

// Definitions stores SLO definitions in slo.definitions. It uses the app
// connection (slo_app).
type Definitions struct {
	conn driver.Conn
}

// NewDefinitions returns a definitions store over the app connection.
func NewDefinitions(conn driver.Conn) *Definitions {
	return &Definitions{conn: conn}
}

const definitionColumns = `id, revision, name, description, source_table, timestamp_field,
	filter_query, good_query, total_query, objective, time_window_type, time_window_duration,
	budgeting_method, timeslice_target, timeslice_window_sec, created_at, updated_at, is_deleted`

const selectDefinitions = `SELECT id, revision, name, description, source_table, timestamp_field,
	filter_query, good_query, total_query, objective, toString(time_window_type), time_window_duration,
	toString(budgeting_method), timeslice_target, timeslice_window_sec, created_at, updated_at
FROM slo.definitions FINAL
WHERE is_deleted = 0`

// Insert writes a new definition.
func (d *Definitions) Insert(ctx context.Context, s slo.SLO) error {
	return d.write(ctx, s)
}

// Update writes a new version of a definition. s.UpdatedAt must be later
// than the stored version's, or the new row may lose the FINAL dedup.
func (d *Definitions) Update(ctx context.Context, s slo.SLO) error {
	return d.write(ctx, s)
}

func (d *Definitions) write(ctx context.Context, s slo.SLO) error {
	if s.ID == uuid.Nil {
		return errors.New("store: definition without id")
	}
	var tsTarget *float64
	var tsWindow *uint32
	if ts := s.Objective.Timeslice; ts != nil {
		dur, err := slo.ParseSlice(ts.Window)
		if err != nil {
			return fmt.Errorf("store: %w", err)
		}
		target, sec := ts.Target, uint32(dur.Seconds())
		tsTarget, tsWindow = &target, &sec
	}

	batch, err := d.conn.PrepareBatch(ctx, "INSERT INTO slo.definitions ("+definitionColumns+")")
	if err != nil {
		return fmt.Errorf("store: prepare definitions insert: %w", err)
	}
	defer func() { _ = batch.Abort() }()
	if err := batch.Append(
		s.ID, s.Revision, s.Name, s.Description,
		s.Indicator.Source.Table, s.Indicator.Source.TimestampField,
		s.Indicator.Filter, s.Indicator.Good, s.Indicator.Total,
		s.Objective.Target, string(s.TimeWindow.Type), s.TimeWindow.Duration,
		string(s.BudgetingMethod), tsTarget, tsWindow,
		s.CreatedAt.UTC(), s.UpdatedAt.UTC(), uint8(0),
	); err != nil {
		return fmt.Errorf("store: append definition %s: %w", s.ID, err)
	}
	if err := batch.Send(); err != nil {
		return fmt.Errorf("store: insert definition %s: %w", s.ID, err)
	}
	return nil
}

// SoftDelete marks a definition deleted by appending a copy of its latest row
// with is_deleted = 1 and updated_at = at. Deleting a missing or already
// deleted definition is a no-op.
func (d *Definitions) SoftDelete(ctx context.Context, id uuid.UUID, at time.Time) error {
	ctx = clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{
		"id": id.String(),
		"at": at.UTC().Format("2006-01-02 15:04:05.000"),
	}))
	err := d.conn.Exec(ctx, `INSERT INTO slo.definitions (`+definitionColumns+`)
SELECT id, revision, name, description, source_table, timestamp_field,
	filter_query, good_query, total_query, objective, time_window_type, time_window_duration,
	budgeting_method, timeslice_target, timeslice_window_sec, created_at,
	toDateTime64({at:String}, 3, 'UTC'), toUInt8(1)
FROM slo.definitions FINAL
WHERE id = {id:UUID} AND is_deleted = 0`)
	if err != nil {
		return fmt.Errorf("store: soft delete definition %s: %w", id, err)
	}
	return nil
}

// Get returns the latest live version of a definition, or slo.ErrNotFound.
func (d *Definitions) Get(ctx context.Context, id uuid.UUID) (slo.SLO, error) {
	ctx = clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"id": id.String()}))
	out, err := d.query(ctx, selectDefinitions+" AND id = {id:UUID}")
	if err != nil {
		return slo.SLO{}, err
	}
	switch len(out) {
	case 0:
		return slo.SLO{}, slo.ErrNotFound
	case 1:
		return out[0], nil
	}
	return slo.SLO{}, fmt.Errorf("store: %d live rows for definition %s (FINAL missing?)", len(out), id)
}

// List returns every live definition ordered by name.
func (d *Definitions) List(ctx context.Context) ([]slo.SLO, error) {
	return d.query(ctx, selectDefinitions+" ORDER BY name, id")
}

func (d *Definitions) query(ctx context.Context, q string) ([]slo.SLO, error) {
	rows, err := d.conn.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("store: query definitions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []slo.SLO{}
	for rows.Next() {
		var (
			s                    slo.SLO
			windowType, method   string
			tsTarget             *float64
			tsWindow             *uint32
			createdAt, updatedAt time.Time
		)
		if err := rows.Scan(
			&s.ID, &s.Revision, &s.Name, &s.Description,
			&s.Indicator.Source.Table, &s.Indicator.Source.TimestampField,
			&s.Indicator.Filter, &s.Indicator.Good, &s.Indicator.Total,
			&s.Objective.Target, &windowType, &s.TimeWindow.Duration,
			&method, &tsTarget, &tsWindow, &createdAt, &updatedAt,
		); err != nil {
			return nil, fmt.Errorf("store: scan definition: %w", err)
		}
		s.TimeWindow.Type = slo.TimeWindowType(windowType)
		s.BudgetingMethod = slo.BudgetingMethod(method)
		if tsTarget != nil && tsWindow != nil {
			s.Objective.Timeslice = &slo.Timeslice{Target: *tsTarget, Window: slo.FormatSlice(*tsWindow)}
		}
		s.CreatedAt, s.UpdatedAt = createdAt.UTC(), updatedAt.UTC()
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read definitions: %w", err)
	}
	return out, nil
}
