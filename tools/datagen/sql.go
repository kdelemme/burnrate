package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// baselineErrorRate is the share of 5xx responses outside incidents (0.05%).
const baselineErrorRate = 0.0005

// buildInsert returns a server-side INSERT ... SELECT FROM numbers(n) that
// writes n rows spread evenly over [from, to). Every interpolated value is a
// number or a service name from the fixed services list (checked by
// validateIncident), never free-form input.
func buildInsert(from, to time.Time, n uint64, incidents []incident) string {
	var b strings.Builder
	fmt.Fprintf(&b, `INSERT INTO logs.http_requests (timestamp, service, route, method, status, duration_ms)
SELECT
    ts,
    service,
    multiIf(
        service = 'api',      ['/v1/users', '/v1/orders', '/v1/items'][1 + rand(2) %% 3],
        service = 'checkout', ['/cart', '/pay'][1 + rand(2) %% 2],
                              ['/search', '/suggest'][1 + rand(2) %% 2]) AS route,
    if(route IN ('/pay', '/v1/orders'), 'POST', 'GET') AS method,
    toUInt16(multiIf(
        randCanonical(3) < err_rate, [500, 502, 503, 504][1 + rand(4) %% 4],
        randCanonical(5) < 0.02, 404,
        200)) AS status,
    toUInt32(least(60000, greatest(1, round(base_ms * latency_mult * exp(randNormal(0, 0.5)))))) AS duration_ms
FROM
(
    SELECT
        toInt64(%d + intDiv(number * %d, %d)) AS ts_ms,
        fromUnixTimestamp64Milli(ts_ms) AS ts,
        ['api', 'checkout', 'search'][1 + rand(1) %% 3] AS service,
        multiIf(service = 'api', 40, service = 'checkout', 100, 60) AS base_ms,
        %s AS err_rate,
        %s AS latency_mult
    FROM numbers(%d)
)`,
		from.UnixMilli(), to.Sub(from).Milliseconds(), n,
		incidentExpr(incidents, kindErrors, baselineErrorRate),
		incidentExpr(incidents, kindLatency, 1),
		n)
	return b.String()
}

// incidentExpr returns a multiIf picking the incident value for rows inside an
// incident of the given kind, else def.
func incidentExpr(incidents []incident, kind string, def float64) string {
	var conds []string
	for _, inc := range incidents {
		if inc.Kind != kind {
			continue
		}
		conds = append(conds, fmt.Sprintf("service = '%s' AND ts_ms >= %d AND ts_ms < %d, %s",
			inc.Service, inc.Start.UnixMilli(), inc.End.UnixMilli(), formatFloat(inc.Value)))
	}
	if len(conds) == 0 {
		return formatFloat(def)
	}
	return "multiIf(" + strings.Join(conds, ", ") + ", " + formatFloat(def) + ")"
}

func formatFloat(f float64) string {
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0" // keep every branch Float64
	}
	return s
}
