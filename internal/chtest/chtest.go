//go:build integration

// Package chtest starts a throwaway ClickHouse for integration tests: the
// pinned server image, the repo's server config and init scripts (users,
// grants, dev source table) and the goose migrations.
//
// Integration tests carry the `integration` build tag and need Docker:
//
//	go test -tags=integration ./...
package chtest

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"slo-clickhouse/internal/chdb"
	"slo-clickhouse/internal/migrations"
)

// Image is the ClickHouse server image. Keep in sync with docker-compose.yml.
// Override with CHTEST_IMAGE.
const Image = "clickhouse/clickhouse-server:26.8.61.11"

// Credentials used inside the test container. The app and reader passwords
// are the dev values from deploy/clickhouse/initdb/00-users.sql.
const (
	AdminUser      = "admin"
	AdminPassword  = "admin_test_password"
	AppUser        = "slo_app"
	AppPassword    = "slo_app_dev_password" //nolint:gosec // dev-only test password from 00-users.sql
	ReaderUser     = "slo_reader"
	ReaderPassword = "slo_reader_dev_password" //nolint:gosec // dev-only test password from 00-users.sql
)

// ClickHouse is a running, initialised and migrated server.
type ClickHouse struct {
	// Addr is the host:port of the native protocol.
	Addr string
	// Admin, App and Reader are native connections as the three users.
	Admin  driver.Conn
	App    driver.Conn
	Reader driver.Conn
	// AdminDB is a database/sql handle as the admin user.
	AdminDB *sql.DB
}

// Start starts a fresh ClickHouse container for the test, applies the init
// scripts and migrations, and returns connections for the three users. The
// container and connections are cleaned up when the test ends.
func Start(t testing.TB) *ClickHouse {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	root := repoRoot(t)
	initScripts, err := filepath.Glob(filepath.Join(root, "deploy", "clickhouse", "initdb", "*.sql"))
	if err != nil || len(initScripts) == 0 {
		t.Fatalf("chtest: no init scripts found under %s: %v", root, err)
	}

	img := Image
	if v := os.Getenv("CHTEST_IMAGE"); v != "" {
		img = v
	}
	ctr, err := tcclickhouse.Run(ctx, img,
		tcclickhouse.WithUsername(AdminUser),
		tcclickhouse.WithPassword(AdminPassword),
		tcclickhouse.WithInitScripts(initScripts...),
		tcclickhouse.WithConfigFile(filepath.Join(root, "deploy", "clickhouse", "config.d", "timezone.xml")),
		testcontainers.WithEnv(map[string]string{
			"CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT": "1",
			"TZ":                                   "UTC",
		}),
	)
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatalf("chtest: start clickhouse: %v", err)
	}

	host, err := ctr.ConnectionHost(ctx)
	if err != nil {
		t.Fatalf("chtest: connection host: %v", err)
	}

	ch := &ClickHouse{Addr: host}
	open := func(user, password string) driver.Conn {
		conn, err := chdb.Open(ctx, host, user, password, chdb.WithMaxWait(30*time.Second))
		if err != nil {
			t.Fatalf("chtest: connect as %s: %v", user, err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	ch.Admin = open(AdminUser, AdminPassword)

	ch.AdminDB, err = chdb.OpenDB(ctx, host, AdminUser, AdminPassword, chdb.WithMaxWait(30*time.Second))
	if err != nil {
		t.Fatalf("chtest: open admin db: %v", err)
	}
	t.Cleanup(func() { _ = ch.AdminDB.Close() })

	if _, err := migrations.Up(ctx, ch.AdminDB, nil); err != nil {
		t.Fatalf("chtest: migrations: %v", err)
	}

	ch.App = open(AppUser, AppPassword)
	ch.Reader = open(ReaderUser, ReaderPassword)
	return ch
}

var (
	rootOnce sync.Once
	rootDir  string
	rootErr  error
)

// repoRoot walks up from the working directory to the directory holding go.mod.
func repoRoot(t testing.TB) string {
	t.Helper()
	rootOnce.Do(func() {
		dir, err := os.Getwd()
		if err != nil {
			rootErr = err
			return
		}
		for {
			if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
				rootDir = dir
				return
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				rootErr = fmt.Errorf("go.mod not found above working directory")
				return
			}
			dir = parent
		}
	})
	if rootErr != nil {
		t.Fatalf("chtest: %v", rootErr)
	}
	return rootDir
}
