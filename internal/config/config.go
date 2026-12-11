// Package config loads the environment configuration shared by every binary
// (api, worker, migrate, datagen).
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

// ClickHouse holds the connection settings for the three ClickHouse users.
type ClickHouse struct {
	// Addr is the native-protocol address, host:port.
	Addr string
	// AdminUser/AdminPassword: migrations and dev tooling only.
	AdminUser     string
	AdminPassword string
	// AppUser/AppPassword: read/write on the slo database only.
	AppUser     string
	AppPassword string
	// ReaderUser/ReaderPassword: readonly, SELECT on allowlisted source databases.
	ReaderUser     string
	ReaderPassword string
}

// Config is the typed configuration for all binaries. Not every binary uses
// every field.
type Config struct {
	ClickHouse ClickHouse

	// SourceDatabases is the allowlist of databases SLO indicators may read from.
	SourceDatabases []string
	// RawRetention bounds how far back a backfill may read raw source data.
	RawRetention time.Duration
	// RollupInterval is the worker cycle period.
	RollupInterval time.Duration
	// RollupDelay is subtracted from now() to absorb source ingestion lag.
	RollupDelay time.Duration
	// RollupOverlap is how far behind the watermark each live cycle recomputes.
	RollupOverlap time.Duration
	// BackfillChunk is the size of one backfill step.
	BackfillChunk time.Duration
	// BackfillBudget is the time a worker cycle may spend on backfill.
	BackfillBudget time.Duration

	// APIListenAddr is the API HTTP listen address.
	APIListenAddr string
	// APICORSOrigins are the origins allowed by the API CORS middleware.
	APICORSOrigins []string
	// WorkerListenAddr is the worker health endpoint listen address.
	WorkerListenAddr string

	// LogLevel is the minimum slog level.
	LogLevel slog.Level
}

// Env var names.
const (
	EnvClickHouseAddr          = "CLICKHOUSE_ADDR"
	EnvClickHouseAdminUser     = "CLICKHOUSE_ADMIN_USER"
	EnvClickHouseAdminPassword = "CLICKHOUSE_ADMIN_PASSWORD"
	EnvAppUser                 = "SLO_APP_USER"
	EnvAppPassword             = "SLO_APP_PASSWORD"
	EnvReaderUser              = "SLO_READER_USER"
	EnvReaderPassword          = "SLO_READER_PASSWORD" //nolint:gosec // env var name, not a credential
	EnvSourceDatabases         = "SLO_SOURCE_DATABASES"
	EnvRawRetention            = "SLO_RAW_RETENTION"
	EnvRollupInterval          = "SLO_ROLLUP_INTERVAL"
	EnvRollupDelay             = "SLO_ROLLUP_DELAY"
	EnvRollupOverlap           = "SLO_ROLLUP_OVERLAP"
	EnvBackfillChunk           = "SLO_BACKFILL_CHUNK"
	EnvBackfillBudget          = "SLO_BACKFILL_BUDGET"
	EnvAPIListenAddr           = "API_LISTEN_ADDR"
	EnvAPICORSOrigins          = "API_CORS_ORIGINS"
	EnvWorkerListenAddr        = "WORKER_LISTEN_ADDR"
	EnvLogLevel                = "LOG_LEVEL"
)

// Load reads the configuration from the process environment. Unset or empty
// variables take their default. Passwords have no default.
func Load() (Config, error) {
	return LoadFrom(os.LookupEnv)
}

// LoadFrom reads the configuration through lookup (os.LookupEnv in production).
func LoadFrom(lookup func(string) (string, bool)) (Config, error) {
	r := reader{lookup: lookup}
	cfg := Config{
		ClickHouse: ClickHouse{
			Addr:           r.str(EnvClickHouseAddr, "localhost:9000"),
			AdminUser:      r.str(EnvClickHouseAdminUser, "admin"),
			AdminPassword:  r.str(EnvClickHouseAdminPassword, ""),
			AppUser:        r.str(EnvAppUser, "slo_app"),
			AppPassword:    r.str(EnvAppPassword, ""),
			ReaderUser:     r.str(EnvReaderUser, "slo_reader"),
			ReaderPassword: r.str(EnvReaderPassword, ""),
		},
		SourceDatabases:  r.list(EnvSourceDatabases, "logs"),
		RawRetention:     r.duration(EnvRawRetention, "35d"),
		RollupInterval:   r.duration(EnvRollupInterval, "1m"),
		RollupDelay:      r.duration(EnvRollupDelay, "1m"),
		RollupOverlap:    r.duration(EnvRollupOverlap, "5m"),
		BackfillChunk:    r.duration(EnvBackfillChunk, "24h"),
		BackfillBudget:   r.duration(EnvBackfillBudget, "40s"),
		APIListenAddr:    r.str(EnvAPIListenAddr, ":8080"),
		APICORSOrigins:   r.list(EnvAPICORSOrigins, "http://localhost:5173"),
		WorkerListenAddr: r.str(EnvWorkerListenAddr, ":8081"),
		LogLevel:         r.level(EnvLogLevel, "info"),
	}
	if len(cfg.SourceDatabases) == 0 {
		r.errs = append(r.errs, fmt.Errorf("%s: at least one database is required", EnvSourceDatabases))
	}
	for name, d := range map[string]time.Duration{
		EnvRollupInterval: cfg.RollupInterval,
		EnvBackfillChunk:  cfg.BackfillChunk,
		EnvBackfillBudget: cfg.BackfillBudget,
		EnvRawRetention:   cfg.RawRetention,
	} {
		if d <= 0 {
			r.errs = append(r.errs, fmt.Errorf("%s: must be positive", name))
		}
	}
	if err := errors.Join(r.errs...); err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}
	return cfg, nil
}

// ParseDuration parses a Go duration (time.ParseDuration) or a whole number of
// days with a "d" suffix, e.g. "35d".
func ParseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q", s)
	}
	return d, nil
}

// reader collects parse errors so Load reports all of them at once.
type reader struct {
	lookup func(string) (string, bool)
	errs   []error
}

func (r *reader) str(key, def string) string {
	if v, ok := r.lookup(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func (r *reader) list(key, def string) []string {
	var out []string
	for part := range strings.SplitSeq(r.str(key, def), ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (r *reader) duration(key, def string) time.Duration {
	d, err := ParseDuration(r.str(key, def))
	if err != nil {
		r.errs = append(r.errs, fmt.Errorf("%s: %w", key, err))
	}
	return d
}

func (r *reader) level(key, def string) slog.Level {
	var l slog.Level
	if err := l.UnmarshalText([]byte(r.str(key, def))); err != nil {
		r.errs = append(r.errs, fmt.Errorf("%s: %w", key, err))
	}
	return l
}
