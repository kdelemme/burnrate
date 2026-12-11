// Package rollup computes the per-minute good/total rollup of SLO indicators
// (slo.rollup_1m): live increments behind the watermark and backfills of new
// revisions, run by the worker each cycle.
//
// The rollup SELECT runs on the readonly reader connection (slo_reader) with
// server-side {from}/{to} parameters; the resulting rows are batch-inserted on
// the app connection (slo_app). See the plan's Open Questions: a readonly
// user cannot run INSERT ... SELECT.
package rollup

import (
	"fmt"
	"time"

	"slo-clickhouse/internal/slo"
	"slo-clickhouse/internal/sqlguard"
)

// Query parameter names of the rollup SELECT. Both are minute-aligned UTC
// times formatted with ParamTime.
const (
	ParamFrom = "from"
	ParamTo   = "to"
)

// ParamTime formats a time for a {name:DateTime('UTC')} parameter.
func ParamTime(t time.Time) string {
	return t.UTC().Format(time.DateTime)
}

// BuildSelect returns the rollup SELECT for an SLO's indicator (doc "Rollup",
// without the INSERT): per-minute countIf(good) and count() over
// [{from}, {to}), restricted to filter and total. Result columns, in order:
// minute (DateTime), good (UInt64), total (UInt64).
//
// The source must be an allowlisted db.table and the timestamp a valid
// identifier; fragments must pass the lexical guard. These checks repeat the
// create/update-time validation (defence in depth: definitions may predate
// guard changes). Callers should also run sqlguard.Guard.ValidateFragment.
// Output aliases are prefixed so they cannot shadow source columns used in the
// fragments.
func BuildSelect(def slo.SLO, allowedDBs []string) (string, error) {
	ind := def.Indicator
	db, table, err := sqlguard.ParseTable(ind.Source.Table, allowedDBs)
	if err != nil {
		return "", fmt.Errorf("rollup: source of %s: %w", def.ID, err)
	}
	if err := sqlguard.ValidateIdentifier(ind.Source.TimestampField); err != nil {
		return "", fmt.Errorf("rollup: timestamp field of %s: %w", def.ID, err)
	}
	if ind.Good == "" || ind.Total == "" {
		return "", fmt.Errorf("rollup: %s: good and total are required", def.ID)
	}
	for _, f := range []string{ind.Filter, ind.Good, ind.Total} {
		if f == "" {
			continue
		}
		if err := sqlguard.CheckLexical(f); err != nil {
			return "", fmt.Errorf("rollup: fragment of %s: %w", def.ID, err)
		}
	}
	filter := ind.Filter
	if filter == "" {
		filter = "1"
	}
	ts := sqlguard.QuoteIdentifier(ind.Source.TimestampField)
	return "SELECT toStartOfMinute(" + ts + ") AS __slo_ts, countIf(" + ind.Good + ") AS __slo_good, count() AS __slo_total" +
		" FROM " + sqlguard.QuoteTable(db, table) +
		" WHERE " + ts + " >= {" + ParamFrom + ":DateTime('UTC')} AND " + ts + " < {" + ParamTo + ":DateTime('UTC')}" +
		" AND (" + filter + ") AND (" + ind.Total + ")" +
		" GROUP BY __slo_ts ORDER BY __slo_ts", nil
}
