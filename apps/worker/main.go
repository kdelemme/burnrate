// Command worker runs the per-minute cycle: live rollup increments, then
// backfills within a time budget (internal/rollup). Phase 7 adds the alert
// evaluator between the two (rollup.WithStepAfterLive).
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
	"slo-clickhouse/internal/rollup"
	"slo-clickhouse/internal/sqlguard"
	"slo-clickhouse/internal/store"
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

	// SELECTs run as slo_reader, INSERTs as slo_app (plan Open Questions).
	writer := rollup.NewWriter(reader, app, cfg.SourceDatabases, sqlguard.New(reader, cfg.SourceDatabases), nil)
	engine := rollup.NewEngine(store.NewDefinitions(app), store.NewWatermarks(app), writer, rollup.Config{
		Delay:          cfg.RollupDelay,
		Overlap:        cfg.RollupOverlap,
		BackfillChunk:  cfg.BackfillChunk,
		BackfillBudget: cfg.BackfillBudget,
		RawRetention:   cfg.RawRetention,
	}, rollup.WithLogger(logger))

	l := newLoop(cfg.RollupInterval, rollupCycle(engine, logger), logger)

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

	logger.Info("worker started",
		slog.String("interval", cfg.RollupInterval.String()),
		slog.String("delay", cfg.RollupDelay.String()),
		slog.String("overlap", cfg.RollupOverlap.String()),
		slog.String("backfill_chunk", cfg.BackfillChunk.String()),
		slog.String("backfill_budget", cfg.BackfillBudget.String()),
		slog.String("raw_retention", cfg.RawRetention.String()))
	l.run(ctx) // returns after the in-flight cycle finishes
	logger.Info("worker shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// cycleRunner is the rollup engine as seen by the worker loop.
type cycleRunner interface {
	RunCycle(ctx context.Context, now time.Time) (rollup.Stats, error)
}

// rollupCycle runs one engine cycle and logs its stats. A cycle still in
// progress (never the case with the synchronous loop) skips the tick.
func rollupCycle(engine cycleRunner, logger *slog.Logger) cycleFunc {
	return func(ctx context.Context, now time.Time) error {
		st, err := engine.RunCycle(ctx, now)
		if errors.Is(err, rollup.ErrCycleInProgress) {
			logger.Warn("previous cycle still running; skipping tick", slog.Time("now", now))
			return nil
		}
		if err != nil {
			return err
		}
		logger.Info("worker cycle",
			slog.Time("now", now),
			slog.Int("slos", st.SLOs),
			slog.Int("live_slos", st.LiveSLOs),
			slog.Int("live_rows", st.LiveRows),
			slog.Int("live_skipped", st.LiveSkipped),
			slog.Int("backfill_started", st.BackfillStarted),
			slog.Int("backfill_chunks", st.BackfillChunks),
			slog.Int("backfill_rows", st.BackfillRows),
			slog.Int("backfill_completed", st.BackfillCompleted),
			slog.Int("backfill_pending", st.BackfillPending),
			slog.Bool("backfill_budget_exhausted", st.BudgetExhausted),
			slog.Int("errors", st.Errors),
			slog.String("took", st.Took.Round(time.Millisecond).String()))
		return nil
	}
}
