//go:build integration

package migrations_test

import (
	"context"
	"strings"
	"testing"

	"slo-clickhouse/internal/chtest"
	"slo-clickhouse/internal/migrations"
)

// TestSchemaAndUsers proves the init scripts and migrations apply and that the
// users have the intended privileges.
func TestSchemaAndUsers(t *testing.T) {
	ch := chtest.Start(t)
	ctx := context.Background()

	t.Run("tables exist", func(t *testing.T) {
		for _, table := range []string{"slo.definitions", "slo.rollup_1m", "slo.rollup_watermark", "logs.http_requests"} {
			db, name, _ := strings.Cut(table, ".")
			var n uint64
			if err := ch.Admin.QueryRow(ctx,
				"SELECT count() FROM system.tables WHERE database = ? AND name = ?", db, name).Scan(&n); err != nil {
				t.Fatalf("%s: %v", table, err)
			}
			if n != 1 {
				t.Errorf("table %s missing", table)
			}
		}
	})

	t.Run("migrations are idempotent", func(t *testing.T) {
		res, err := migrations.Up(ctx, ch.AdminDB, nil)
		if err != nil {
			t.Fatalf("second Up: %v", err)
		}
		if len(res) != 0 {
			t.Errorf("second Up applied %d migrations, want 0", len(res))
		}
	})

	t.Run("server timezone is UTC", func(t *testing.T) {
		var tz string
		if err := ch.Admin.QueryRow(ctx, "SELECT timezone()").Scan(&tz); err != nil {
			t.Fatal(err)
		}
		if tz != "UTC" {
			t.Errorf("timezone = %q, want UTC", tz)
		}
	})

	seed := "INSERT INTO logs.http_requests (timestamp, service, route, method, status, duration_ms) " +
		"VALUES (now64(3), 'api', '/v1/users', 'GET', 200, 12)"
	if err := ch.Admin.Exec(ctx, seed); err != nil {
		t.Fatalf("seed source row: %v", err)
	}

	tests := []struct {
		name    string
		as      string
		query   string
		allowed bool
	}{
		{"reader selects source", "reader", "SELECT count() FROM logs.http_requests", true},
		{"reader selects system.columns", "reader", "SELECT count() FROM system.columns WHERE database = 'logs'", true},
		{"reader cannot insert source", "reader", seed, false},
		{"reader cannot insert slo", "reader", "INSERT INTO slo.rollup_1m (slo_id, revision, ts, good, total, computed_at) VALUES (generateUUIDv4(), 1, now(), 1, 1, now64(3))", false},
		{"reader cannot read slo", "reader", "SELECT count() FROM slo.definitions", false},
		{"reader cannot change settings", "reader", "SELECT 1 SETTINGS max_execution_time = 1000", false},
		{"app inserts slo", "app", "INSERT INTO slo.rollup_1m (slo_id, revision, ts, good, total, computed_at) VALUES (generateUUIDv4(), 1, now(), 1, 1, now64(3))", true},
		{"app selects slo", "app", "SELECT count() FROM slo.rollup_1m FINAL", true},
		{"app deletes slo", "app", "ALTER TABLE slo.rollup_1m DELETE WHERE revision = 999 SETTINGS mutations_sync = 2", true},
		{"app cannot read source", "app", "SELECT count() FROM logs.http_requests", false},
		{"app cannot insert source", "app", seed, false},
		{"app cannot drop slo tables", "app", "DROP TABLE slo.definitions", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn := ch.Reader
			if tt.as == "app" {
				conn = ch.App
			}
			var err error
			if strings.HasPrefix(tt.query, "SELECT") {
				var rows interface{ Close() error }
				rows, err = conn.Query(ctx, tt.query)
				if err == nil {
					_ = rows.Close()
				}
			} else {
				err = conn.Exec(ctx, tt.query)
			}
			switch {
			case tt.allowed && err != nil:
				t.Errorf("expected success, got %v", err)
			case !tt.allowed && err == nil:
				t.Errorf("expected access error, query succeeded")
			case !tt.allowed && !strings.Contains(err.Error(), "ACCESS_DENIED") &&
				!strings.Contains(err.Error(), "Not enough privileges") &&
				!strings.Contains(err.Error(), "readonly"):
				t.Errorf("expected a privilege error, got %v", err)
			}
		})
	}
}
