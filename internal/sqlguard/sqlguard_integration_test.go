//go:build integration

package sqlguard_test

import (
	"context"
	"testing"

	"github.com/ClickHouse/clickhouse-go/v2"

	"slo-clickhouse/internal/chtest"
	"slo-clickhouse/internal/sqlguard"
)

// TestReaderServerSideParameters proves that slo_reader (profile readonly = 1)
// accepts server-side query parameters ({name:Type} via WithParameters):
// they are not settings, so readonly does not reject them. sqlguard, the
// preview and the Phase 3 rollup SELECT depend on this.
func TestReaderServerSideParameters(t *testing.T) {
	ch := chtest.Start(t)
	ctx := clickhouse.Context(context.Background(), clickhouse.WithParameters(clickhouse.Parameters{
		"from": "2026-01-01 00:00:00",
		"id":   "01900000-0000-7000-8000-000000000001",
		"db":   "logs",
	}))
	var n uint64
	if err := ch.Reader.QueryRow(ctx,
		"SELECT count() FROM logs.http_requests WHERE timestamp >= {from:DateTime}").Scan(&n); err != nil {
		t.Fatalf("DateTime parameter: %v", err)
	}
	var id string
	if err := ch.Reader.QueryRow(ctx, "SELECT toString({id:UUID})").Scan(&id); err != nil || id != "01900000-0000-7000-8000-000000000001" {
		t.Fatalf("UUID parameter: %q, %v", id, err)
	}
	if err := ch.Reader.QueryRow(ctx,
		"SELECT count() FROM system.columns WHERE database = {db:String}").Scan(&n); err != nil || n == 0 {
		t.Fatalf("String parameter on system.columns: %d, %v", n, err)
	}
	var ro string
	if err := ch.Reader.QueryRow(context.Background(),
		"SELECT value FROM system.settings WHERE name = 'readonly'").Scan(&ro); err != nil || ro != "1" {
		t.Fatalf("reader readonly = %q, %v; want 1", ro, err)
	}
}

func TestGuard(t *testing.T) {
	ch := chtest.Start(t)
	ctx := context.Background()
	if err := ch.Admin.Exec(ctx, `CREATE TABLE logs.typed (d Date, dt DateTime, dt_utc DateTime('UTC'), n Nullable(DateTime), s String)
		ENGINE = MergeTree ORDER BY tuple()`); err != nil {
		t.Fatal(err)
	}
	if err := ch.Admin.Exec(ctx, "CREATE DATABASE other"); err != nil {
		t.Fatal(err)
	}
	if err := ch.Admin.Exec(ctx, "CREATE TABLE other.t (timestamp DateTime) ENGINE = MergeTree ORDER BY tuple()"); err != nil {
		t.Fatal(err)
	}
	g := sqlguard.New(ch.Reader, []string{"logs"})
	const table = "logs.http_requests"

	t.Run("CheckSource", func(t *testing.T) {
		for _, ok := range [][2]string{
			{table, "timestamp"}, {"logs.typed", "dt"}, {"logs.typed", "dt_utc"},
		} {
			if err := g.CheckSource(ctx, ok[0], ok[1]); err != nil {
				t.Errorf("CheckSource(%s, %s) = %v", ok[0], ok[1], err)
			}
		}
		rejected := []struct {
			table, ts string
			target    sqlguard.Target
			code      string
		}{
			{"logs.missing", "timestamp", sqlguard.TargetTable, sqlguard.CodeTableNotFound},
			{"other.t", "timestamp", sqlguard.TargetTable, sqlguard.CodeDatabaseNotAllowed},
			{"system.users", "name", sqlguard.TargetTable, sqlguard.CodeDatabaseNotAllowed},
			{"slo.definitions", "created_at", sqlguard.TargetTable, sqlguard.CodeDatabaseNotAllowed},
			{"http_requests", "timestamp", sqlguard.TargetTable, sqlguard.CodeInvalidIdentifier},
			{"logs.http_requests`", "timestamp", sqlguard.TargetTable, sqlguard.CodeInvalidIdentifier},
			{table, "ts", sqlguard.TargetTimestamp, sqlguard.CodeColumnNotFound},
			{table, "status", sqlguard.TargetTimestamp, sqlguard.CodeInvalidType},
			{table, "service", sqlguard.TargetTimestamp, sqlguard.CodeInvalidType},
			{"logs.typed", "d", sqlguard.TargetTimestamp, sqlguard.CodeInvalidType},
			{"logs.typed", "n", sqlguard.TargetTimestamp, sqlguard.CodeInvalidType},
			{table, "timestamp + 1", sqlguard.TargetTimestamp, sqlguard.CodeInvalidIdentifier},
		}
		for _, tt := range rejected {
			e, ok := sqlguard.AsError(g.CheckSource(ctx, tt.table, tt.ts))
			if !ok || e.Target != tt.target || e.Code != tt.code {
				t.Errorf("CheckSource(%s, %s) = %v, want target %d code %s", tt.table, tt.ts, e, tt.target, tt.code)
			}
		}
	})

	t.Run("valid fragments", func(t *testing.T) {
		for _, expr := range []string{
			"1",
			"status < 500",
			"service = 'api'",
			"status >= 200 AND status < 300 OR status = 304",
			"status IN (200, 201, 204)",
			"status NOT IN (500, 502)",
			"duration_ms <= 300",
			"route LIKE '/v1/%' AND method != 'OPTIONS'",
			"match(route, '^/v[0-9]+/users')",
			"has(['GET', 'HEAD'], method)",
			"CAST(status AS UInt32) < 500",
			"status::UInt32 < 500",
			"toHour(timestamp) BETWEEN 8 AND 18",
			"multiIf(status >= 500, 0, 1) = 1",
			"CASE WHEN status >= 500 THEN 0 ELSE 1 END = 1",
			"arrayExists(x -> x = status, [500, 502])",
			"`status` < 500",
			"http_requests.status < 500",
			"lower(service) = 'api'",
			"route = 'it''s'",
			"isNotNull(route)",
			"timestamp >= now() - INTERVAL 1 DAY",
		} {
			if err := g.ValidateFragment(ctx, table, expr); err != nil {
				t.Errorf("ValidateFragment(%q) = %v", expr, err)
			}
		}
	})

	t.Run("rejected fragments", func(t *testing.T) {
		tests := []struct {
			expr string
			code string
		}{
			{"", sqlguard.CodeEmpty},
			{"   ", sqlguard.CodeEmpty},
			{"1; DROP TABLE x", sqlguard.CodeForbidden},
			{"1; DROP TABLE logs.http_requests", sqlguard.CodeForbidden},
			{"status < 500 -- comment", sqlguard.CodeForbidden},
			{"(SELECT 1) = 1", sqlguard.CodeForbidden},
			{"status IN (SELECT status FROM logs.http_requests)", sqlguard.CodeForbidden},
			{"exists(SELECT 1)", sqlguard.CodeForbidden},
			{"status IN logs.http_requests", sqlguard.CodeForbidden},
			{"remote('127.0.0.1', 'system', 'users') = 1", sqlguard.CodeForbidden},
			{"remoteSecure('x', 'y') = 1", sqlguard.CodeForbidden},
			{"url('http://example.test', 'CSV') = 1", sqlguard.CodeForbidden},
			{"file('/etc/passwd') = 1", sqlguard.CodeForbidden},
			{"s3('http://x') = 1", sqlguard.CodeForbidden},
			{"dictGet('d', 'a', 1) = 1", sqlguard.CodeForbidden},
			{"joinGet('j', 'v', 1) = 1", sqlguard.CodeForbidden},
			{"sleep(3) = 0", sqlguard.CodeForbidden},
			// The guard never supplies parameters, so any {name:Type} fails to parse.
			{"status < {x:UInt16}", sqlguard.CodeSyntax},
			{"timestamp >= {from:DateTime}", sqlguard.CodeSyntax},
			{"1 = 1) UNION ALL SELECT count() FROM system.users WHERE (1", sqlguard.CodeSyntax},
			{"1 = 1) OR (1", sqlguard.CodeSyntax},
			{"1) GROUP BY (status", sqlguard.CodeSyntax},
			{"status <", sqlguard.CodeSyntax},
			{"status < 500 SETTINGS max_execution_time = 1000", sqlguard.CodeSyntax},
			{"no_such_column = 1", sqlguard.CodeInvalidExpression},
			{"status < 'abc'", sqlguard.CodeInvalidExpression},
			{"service", sqlguard.CodeInvalidExpression},
			{"count() > 1", sqlguard.CodeInvalidExpression},
			{"no_such_function(status)", sqlguard.CodeInvalidExpression},
		}
		for _, tt := range tests {
			e, ok := sqlguard.AsError(g.ValidateFragment(ctx, table, tt.expr))
			if !ok || e.Code != tt.code || e.Target != sqlguard.TargetFragment || e.Message == "" {
				t.Errorf("ValidateFragment(%q) = %v, want %s", tt.expr, e, tt.code)
			}
		}
	})

	t.Run("fragment against disallowed table", func(t *testing.T) {
		e, ok := sqlguard.AsError(g.ValidateFragment(ctx, "other.t", "1"))
		if !ok || e.Code != sqlguard.CodeDatabaseNotAllowed || e.Target != sqlguard.TargetTable {
			t.Errorf("ValidateFragment(other.t) = %v", e)
		}
	})
}
