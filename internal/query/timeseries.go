package query

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
)

// Point is one timeseries bucket [T, T+step). Good/Total and BucketSLI cover
// the bucket; RollingSLI and BudgetRemaining cover the SLO window ending at
// the bucket's end (the last bucket may be partial: it ends at the range end).
// Ratios are nil (JSON null) when their range has no events.
type Point struct {
	T               time.Time `json:"t"`
	Good            uint64    `json:"good"`
	Total           uint64    `json:"total"`
	BucketSLI       *float64  `json:"bucketSli"`
	RollingSLI      *float64  `json:"rollingSli"`
	BudgetRemaining *float64  `json:"budgetRemaining"`
}

// Timeseries is the chart data of one SLO (burn-down and SLI history).
type Timeseries struct {
	SLOID       uuid.UUID `json:"sloId"`
	Revision    uint32    `json:"revision"`
	Backfilling bool      `json:"backfilling"`
	// DataUntil is the serving revision's rollup watermark; nil before the
	// worker starts its backfill.
	DataUntil *time.Time `json:"dataUntil"`
	// From is the first bucket start (requested from aligned down to the
	// step); To is the exclusive end (requested to capped at now and
	// DataUntil). Points cover [From, To).
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// Step is the bucket size, e.g. "1h"; StepSeconds the same in seconds.
	Step        string  `json:"step"`
	StepSeconds int64   `json:"stepSeconds"`
	Objective   float64 `json:"objective"`
	Points      []Point `json:"points"`
}

// TimeseriesTarget is one SLO's timeseries query input.
type TimeseriesTarget struct {
	SLOID    uuid.UUID
	Revision uint32
	// From is the first bucket start (aligned to Step); To the exclusive end.
	From, To time.Time
	Step     time.Duration
	// WindowSec is the SLO window; it must be a multiple of Step.
	WindowSec int64
	Objective float64
}

// TimeseriesSQL is the occurrences/rolling chart query (doc "Queries" →
// Charts): rollup minutes bucketed by {step}, WITH FILL over [lo, to) so
// empty buckets exist (good = total = 0), rolling sums over the {n}+1 buckets
// that make up the SLO window, then buckets ≥ {from}. Parameters: id (UUID),
// rev (UInt32), step (UInt32 seconds), n (UInt32, window/step − 1),
// lo (DateTime, from − window), from, to (DateTime), obj (Float64).
var TimeseriesSQL = `SELECT b, g, t,
  ` + SLIExpr("g", "t") + ` AS bucket_sli,
  ` + SLIExpr("rg", "rt") + ` AS rolling_sli,
  ` + BudgetRemainingExpr("rolling_sli", "{obj:Float64}") + ` AS budget
FROM (
  SELECT b, g, t,
    sum(g) OVER w AS rg,
    sum(t) OVER w AS rt
  FROM (
    SELECT toStartOfInterval(ts, toIntervalSecond({step:UInt32})) AS b, sum(good) AS g, sum(total) AS t
    FROM slo.rollup_1m FINAL
    WHERE slo_id = {id:UUID} AND revision = {rev:UInt32}
      AND ts >= {lo:DateTime('UTC')} AND ts < {to:DateTime('UTC')}
    GROUP BY b
    ORDER BY b WITH FILL FROM {lo:DateTime('UTC')} TO {to:DateTime('UTC')} STEP {step:UInt32}
  )
  WINDOW w AS (ORDER BY b ROWS BETWEEN {n:UInt32} PRECEDING AND CURRENT ROW)
)
WHERE b >= {from:DateTime('UTC')}
ORDER BY b`

// RunTimeseries runs TimeseriesSQL for one target. It returns no points when
// the range is empty.
func RunTimeseries(ctx context.Context, conn driver.Conn, t TimeseriesTarget) ([]Point, error) {
	points := []Point{}
	if !t.To.After(t.From) {
		return points, nil
	}
	stepSec := int64(t.Step / time.Second)
	if stepSec <= 0 || t.WindowSec <= 0 || t.WindowSec%stepSec != 0 {
		return nil, fmt.Errorf("query: timeseries of %s: step %s does not divide window %ds", t.SLOID, t.Step, t.WindowSec)
	}
	ctx = clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{
		"id":   t.SLOID.String(),
		"rev":  strconv.FormatUint(uint64(t.Revision), 10),
		"step": strconv.FormatInt(stepSec, 10),
		"n":    strconv.FormatInt(t.WindowSec/stepSec-1, 10),
		"lo":   ParamTime(t.From.Add(-time.Duration(t.WindowSec) * time.Second)),
		"from": ParamTime(t.From),
		"to":   ParamTime(t.To),
		"obj":  paramFloat(t.Objective),
	}))
	rows, err := conn.Query(ctx, TimeseriesSQL)
	if err != nil {
		return nil, fmt.Errorf("query: timeseries of %s: %w", t.SLOID, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var p Point
		if err := rows.Scan(&p.T, &p.Good, &p.Total, &p.BucketSLI, &p.RollingSLI, &p.BudgetRemaining); err != nil {
			return nil, fmt.Errorf("query: scan timeseries of %s: %w", t.SLOID, err)
		}
		p.T = p.T.UTC()
		p.BucketSLI, p.RollingSLI, p.BudgetRemaining = finite(p.BucketSLI), finite(p.RollingSLI), finite(p.BudgetRemaining)
		points = append(points, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query: read timeseries of %s: %w", t.SLOID, err)
	}
	return points, nil
}
