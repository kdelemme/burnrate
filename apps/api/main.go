// Command api serves the SLO manager REST/JSON API.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"slo-clickhouse/internal/chdb"
	"slo-clickhouse/internal/config"
	"slo-clickhouse/internal/httpapi"
	"slo-clickhouse/internal/query"
	"slo-clickhouse/internal/rollup"
	"slo-clickhouse/internal/slo"
	"slo-clickhouse/internal/sqlguard"
	"slo-clickhouse/internal/store"
)

func main() {
	if err := run(); err != nil {
		slog.Error("api failed", slog.Any("err", err))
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

	slos := slo.NewService(
		store.NewDefinitions(app),
		sqlguard.New(reader, cfg.SourceDatabases),
		slo.ReaderPreviewer{Reader: reader},
	)

	watermarks := store.NewWatermarks(app)

	handler := httpapi.NewRouter(httpapi.Deps{
		Logger:      logger,
		CORSOrigins: cfg.APICORSOrigins,
		SLOs:        slos,
		Rollup:      rollup.NewControl(watermarks, cfg.RawRetention, nil),
		Views:       query.NewService(slos, watermarks, app, query.WithLogger(logger)),
		Ready: func(ctx context.Context) error {
			if err := app.Ping(ctx); err != nil {
				return fmt.Errorf("app conn: %w", err)
			}
			if err := reader.Ping(ctx); err != nil {
				return fmt.Errorf("reader conn: %w", err)
			}
			return nil
		},
	})

	srv := &http.Server{
		Addr:              cfg.APIListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("api listening", slog.String("addr", cfg.APIListenAddr))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	logger.Info("api shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}
