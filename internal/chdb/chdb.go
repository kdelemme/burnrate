// Package chdb opens clickhouse-go v2 connections for the three ClickHouse
// users: admin (migrations, dev tooling), app (slo database) and reader
// (readonly source queries).
package chdb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"slo-clickhouse/internal/config"
)

// Option customises Open.
type Option func(*options)

type options struct {
	ch          clickhouse.Options
	maxWait     time.Duration
	initialWait time.Duration
	logger      *slog.Logger
}

// WithDatabase sets the default database of the connection.
func WithDatabase(db string) Option {
	return func(o *options) { o.ch.Auth.Database = db }
}

// WithMaxWait bounds how long Open retries the initial ping (default 60s).
// Zero means a single attempt.
func WithMaxWait(d time.Duration) Option {
	return func(o *options) { o.maxWait = d }
}

// WithLogger logs retry attempts.
func WithLogger(l *slog.Logger) Option {
	return func(o *options) { o.logger = l }
}

// WithMaxOpenConns sets the connection pool size.
func WithMaxOpenConns(n int) Option {
	return func(o *options) { o.ch.MaxOpenConns = n }
}

func newOptions(addr, user, password string, opts []Option) options {
	o := options{
		ch: clickhouse.Options{
			Protocol: clickhouse.Native,
			Addr:     []string{addr},
			Auth: clickhouse.Auth{
				Username: user,
				Password: password,
			},
			DialTimeout: 5 * time.Second,
			// No settings: readonly users (readonly = 1) reject any
			// client-supplied setting.
			Settings: nil,
		},
		maxWait:     60 * time.Second,
		initialWait: 250 * time.Millisecond,
	}
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// Open opens a native-protocol connection and pings it, retrying with
// exponential backoff until the server answers, ctx is done, or the max wait
// elapses. Retrying covers compose startup ordering.
func Open(ctx context.Context, addr, user, password string, opts ...Option) (driver.Conn, error) {
	o := newOptions(addr, user, password, opts)
	conn, err := clickhouse.Open(&o.ch)
	if err != nil {
		return nil, fmt.Errorf("clickhouse open %s@%s: %w", user, addr, err)
	}
	if err := retryPing(ctx, o, conn.Ping); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("clickhouse ping %s@%s: %w", user, addr, err)
	}
	return conn, nil
}

// OpenDB opens a database/sql handle (used by goose) and pings it with the
// same retry policy as Open.
func OpenDB(ctx context.Context, addr, user, password string, opts ...Option) (*sql.DB, error) {
	o := newOptions(addr, user, password, opts)
	db := clickhouse.OpenDB(&o.ch)
	if err := retryPing(ctx, o, db.PingContext); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("clickhouse ping %s@%s: %w", user, addr, err)
	}
	return db, nil
}

// OpenApp connects as the application user (read/write on slo.*).
func OpenApp(ctx context.Context, cfg config.Config, opts ...Option) (driver.Conn, error) {
	c := cfg.ClickHouse
	return Open(ctx, c.Addr, c.AppUser, c.AppPassword, opts...)
}

// OpenReader connects as the readonly source reader.
func OpenReader(ctx context.Context, cfg config.Config, opts ...Option) (driver.Conn, error) {
	c := cfg.ClickHouse
	return Open(ctx, c.Addr, c.ReaderUser, c.ReaderPassword, opts...)
}

// OpenAdmin connects as the admin user. Migrations and dev tooling only.
func OpenAdmin(ctx context.Context, cfg config.Config, opts ...Option) (driver.Conn, error) {
	c := cfg.ClickHouse
	return Open(ctx, c.Addr, c.AdminUser, c.AdminPassword, opts...)
}

// OpenAdminDB opens a database/sql handle as the admin user (goose).
func OpenAdminDB(ctx context.Context, cfg config.Config, opts ...Option) (*sql.DB, error) {
	c := cfg.ClickHouse
	return OpenDB(ctx, c.Addr, c.AdminUser, c.AdminPassword, opts...)
}

func retryPing(ctx context.Context, o options, ping func(context.Context) error) error {
	deadline := time.Now().Add(o.maxWait)
	wait := o.initialWait
	for attempt := 1; ; attempt++ {
		pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := ping(pingCtx)
		cancel()
		if err == nil {
			return nil
		}
		if isAuthError(err) {
			return err // retrying will not help
		}
		if ctx.Err() != nil || time.Now().Add(wait).After(deadline) {
			return err
		}
		if o.logger != nil {
			o.logger.Warn("clickhouse not ready, retrying",
				slog.String("user", o.ch.Auth.Username), slog.Int("attempt", attempt),
				slog.Duration("wait", wait), slog.Any("err", err))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait = min(wait*2, 5*time.Second)
	}
}

// ClickHouse error codes that mean the credentials or user are wrong.
const (
	codeUnknownUser          = 192
	codeWrongPassword        = 193
	codeRequiredPassword     = 194
	codeAuthenticationFailed = 516
)

func isAuthError(err error) bool {
	var ex *clickhouse.Exception
	if !errors.As(err, &ex) {
		return false
	}
	switch ex.Code {
	case codeUnknownUser, codeWrongPassword, codeRequiredPassword, codeAuthenticationFailed:
		return true
	}
	return false
}
