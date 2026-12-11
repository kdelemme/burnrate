// Command migrate applies the embedded goose migrations for the slo database
// as the ClickHouse admin user.
//
// Usage:
//
//	migrate [up]          apply all pending migrations (default)
//	migrate status        list migrations and their state
//	migrate down-to N     roll back to version N (0 = everything)
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"slo-clickhouse/internal/chdb"
	"slo-clickhouse/internal/config"
	"slo-clickhouse/internal/migrations"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		slog.Error("migrate failed", slog.Any("err", err))
		os.Exit(1)
	}
}

func run(args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(logger)

	cmd := "up"
	if len(args) > 0 {
		cmd = args[0]
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := chdb.OpenAdminDB(ctx, cfg, chdb.WithLogger(logger))
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	p, err := migrations.NewProvider(ctx, db, logger)
	if err != nil {
		return err
	}

	switch cmd {
	case "up":
		res, err := p.Up(ctx)
		if err != nil {
			return fmt.Errorf("up: %w", err)
		}
		v, err := p.GetDBVersion(ctx)
		if err != nil {
			return err
		}
		logger.Info("migrations applied", slog.Int("applied", len(res)), slog.Int64("version", v))
	case "status":
		st, err := p.Status(ctx)
		if err != nil {
			return fmt.Errorf("status: %w", err)
		}
		for _, s := range st {
			applied := "pending"
			if !s.AppliedAt.IsZero() {
				applied = s.AppliedAt.UTC().Format("2006-01-02T15:04:05Z")
			}
			fmt.Printf("%05d  %-8s  %s  %s\n", s.Source.Version, s.State, applied, s.Source.Path)
		}
	case "down-to":
		if len(args) < 2 {
			return errors.New("down-to requires a version argument")
		}
		version, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil || version < 0 {
			return fmt.Errorf("invalid version %q", args[1])
		}
		res, err := p.DownTo(ctx, version)
		if err != nil {
			return fmt.Errorf("down-to %d: %w", version, err)
		}
		logger.Info("migrations rolled back", slog.Int("rolled_back", len(res)), slog.Int64("version", version))
	default:
		return fmt.Errorf("unknown command %q (want up, status or down-to N)", cmd)
	}
	return nil
}
