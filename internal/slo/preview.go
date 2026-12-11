package slo

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"slo-clickhouse/internal/sqlguard"
)

// PreviewWindow is how far back the indicator preview counts events.
const PreviewWindow = "1 HOUR"

// BuildPreviewQuery returns the last-hour preview query for an indicator.
// The indicator must have passed the guard (allowlisted source, validated
// fragments); identifiers are re-checked and quoted here.
func BuildPreviewQuery(ind Indicator) (string, error) {
	db, table, ok := strings.Cut(ind.Source.Table, ".")
	if !ok || sqlguard.ValidateIdentifier(db) != nil || sqlguard.ValidateIdentifier(table) != nil ||
		sqlguard.ValidateIdentifier(ind.Source.TimestampField) != nil {
		return "", fmt.Errorf("slo: preview: invalid source %q/%q", ind.Source.Table, ind.Source.TimestampField)
	}
	filter := ind.Filter
	if filter == "" {
		filter = "1"
	}
	ts := sqlguard.QuoteIdentifier(ind.Source.TimestampField)
	return "SELECT countIf(" + ind.Good + "), count()" +
		" FROM " + sqlguard.QuoteTable(db, table) +
		" WHERE " + ts + " >= now() - INTERVAL " + PreviewWindow + " AND " + ts + " < now()" +
		" AND (" + filter + ") AND (" + ind.Total + ")", nil
}

// Preview counts good and total events of the indicator over the last hour,
// as the reader user. Callers must run the guard checks first. A query
// rejected by ClickHouse (bad data at runtime, row or time limits of the
// reader profile) is returned as a *ValidationError on "indicator";
// connection failures are returned as is.
func Preview(ctx context.Context, reader driver.Conn, ind Indicator) (good, total uint64, err error) {
	q, err := BuildPreviewQuery(ind)
	if err != nil {
		return 0, 0, err
	}
	if err := reader.QueryRow(ctx, q).Scan(&good, &total); err != nil {
		var ex *clickhouse.Exception
		if errors.As(err, &ex) {
			return 0, 0, &ValidationError{Fields: []FieldError{{
				Field: FieldIndicator, Code: CodeQueryFailed,
				Message: fmt.Sprintf("preview query failed: %s (ClickHouse error %d)", strings.TrimSpace(ex.Message), ex.Code),
			}}}
		}
		return 0, 0, fmt.Errorf("slo: preview: %w", err)
	}
	return good, total, nil
}

// ReaderPreviewer adapts Preview to the Previewer interface.
type ReaderPreviewer struct {
	Reader driver.Conn
}

// Preview implements Previewer.
func (p ReaderPreviewer) Preview(ctx context.Context, ind Indicator) (good, total uint64, err error) {
	return Preview(ctx, p.Reader, ind)
}
