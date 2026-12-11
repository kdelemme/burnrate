// Command worker runs the per-minute rollup, backfill and alert-evaluation
// cycle. Phase 1: the cycle only logs.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"slo-clickhouse/internal/chdb"
	"slo-clickhouse/internal/config"
)

func main() {
	if err := run(); err != nil {
		slog.Error("worker failed", slog.Any("err", err))
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	app, err := chdb.OpenApp(ctx, cfg, chdb.WithLogger(logger))
	if err != nil {
		return err
	}
	defer func() { _ = app.Close() }()
	reader, err := chdb.OpenReader(ctx, cfg, chdb.WithLogger(logger))
	if err != nil {
		return err
	}
	defer func() { _ = reader.Close() }()

	l := newLoop(cfg.RollupInterval, func(_ context.Context, now time.Time) error {
		logger.Info("worker cycle", slog.Time("now", now), slog.String("note", "no-op until the rollup engine lands"))
		return nil
	}, logger)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		status, body := l.health()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	})
	srv := &http.Server{Addr: cfg.WorkerListenAddr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		logger.Info("worker health endpoint listening", slog.String("addr", cfg.WorkerListenAddr))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("health endpoint failed", slog.Any("err", err))
			stop()
		}
	}()

	logger.Info("worker started", slog.String("interval", cfg.RollupInterval.String()))
	l.run(ctx) // returns after the in-flight cycle finishes
	logger.Info("worker shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}
