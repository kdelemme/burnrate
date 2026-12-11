// Package migrations embeds the goose SQL migrations for the slo database and
// runs them. Files are named NNNNN_description.sql; later phases add files
// (e.g. 00003_alerting.sql) without code changes.
package migrations

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"log/slog"

	"github.com/pressly/goose/v3"
)

// FS holds every migration file.
//
//go:embed *.sql
var FS embed.FS

// Database is the database that holds the schema and goose's version table.
const Database = "slo"

// VersionTable is goose's version table. It lives in the slo database so the
// admin user's default database does not matter.
const VersionTable = Database + ".goose_db_version"

// NewProvider returns a goose provider for the embedded migrations. db must be
// an admin connection (clickhouse.OpenDB). The slo database is created if
// missing so goose can create its version table.
func NewProvider(ctx context.Context, db *sql.DB, logger *slog.Logger) (*goose.Provider, error) {
	if _, err := db.ExecContext(ctx, "CREATE DATABASE IF NOT EXISTS "+Database); err != nil {
		return nil, fmt.Errorf("create database %s: %w", Database, err)
	}
	opts := []goose.ProviderOption{
		goose.WithTableName(VersionTable),
		goose.WithDisableGlobalRegistry(true),
	}
	if logger != nil {
		opts = append(opts, goose.WithSlog(logger), goose.WithVerbose(true))
	}
	p, err := goose.NewProvider(goose.DialectClickHouse, db, FS, opts...)
	if err != nil {
		return nil, fmt.Errorf("goose provider: %w", err)
	}
	return p, nil
}

// Up applies all pending migrations.
func Up(ctx context.Context, db *sql.DB, logger *slog.Logger) ([]*goose.MigrationResult, error) {
	p, err := NewProvider(ctx, db, logger)
	if err != nil {
		return nil, err
	}
	res, err := p.Up(ctx)
	if err != nil {
		return res, fmt.Errorf("migrate up: %w", err)
	}
	return res, nil
}
