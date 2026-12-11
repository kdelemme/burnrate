// Command datagen (dev only) seeds and continuously writes synthetic HTTP
// request logs into logs.http_requests, with injectable error and latency
// incidents.
//
// Environment (in addition to the shared CLICKHOUSE_* settings):
//
//	DATAGEN_SEED_DAYS    days of history to seed when the table holds < 1h of data
//	DATAGEN_RPS          rows per second, for both the seed and the live stream
//	DATAGEN_INCIDENTS    recurring live incidents, e.g. checkout:errors:0.2:10m@every6h
//	DATAGEN_LISTEN_ADDR  control endpoint address (POST /incident)
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"slo-clickhouse/internal/chdb"
	"slo-clickhouse/internal/config"
)

type settings struct {
	SeedDays   int
	RPS        int
	Schedules  []schedule
	ListenAddr string
}

func loadSettings() (settings, error) {
	s := settings{SeedDays: 35, RPS: 10, ListenAddr: ":8090"}
	var errs []error
	if v := os.Getenv("DATAGEN_SEED_DAYS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 400 {
			errs = append(errs, fmt.Errorf("DATAGEN_SEED_DAYS: want 0..400, got %q", v))
		}
		s.SeedDays = n
	}
	if v := os.Getenv("DATAGEN_RPS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100000 {
			errs = append(errs, fmt.Errorf("DATAGEN_RPS: want 1..100000, got %q", v))
		}
		s.RPS = n
	}
	sched, err := parseSchedules(os.Getenv("DATAGEN_INCIDENTS"))
	if err != nil {
		errs = append(errs, fmt.Errorf("DATAGEN_INCIDENTS: %w", err))
	}
	s.Schedules = sched
	if v := os.Getenv("DATAGEN_LISTEN_ADDR"); v != "" {
		s.ListenAddr = v
	}
	return s, errors.Join(errs...)
}

func main() {
	if err := run(); err != nil {
		slog.Error("datagen failed", slog.Any("err", err))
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
	s, err := loadSettings()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Dev-only tool: writes to the source table as the admin user. slo_app has
	// no access to source databases and slo_reader is readonly.
	conn, err := chdb.OpenAdmin(ctx, cfg, chdb.WithLogger(logger))
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	g := &generator{conn: conn, rps: s.RPS, schedules: s.Schedules, logger: logger}

	srv := &http.Server{Addr: s.ListenAddr, Handler: g.routes(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		logger.Info("control endpoint listening", slog.String("addr", s.ListenAddr))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("control endpoint failed", slog.Any("err", err))
			stop()
		}
	}()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	cursor, err := g.seed(ctx, s.SeedDays)
	if err != nil {
		return err
	}
	return g.live(ctx, cursor)
}

type generator struct {
	conn      driver.Conn
	rps       int
	schedules []schedule
	logger    *slog.Logger

	mu     sync.Mutex
	manual []incident
}

// extent returns the row count and timestamp range of logs.http_requests.
func (g *generator) extent(ctx context.Context) (count uint64, minTS, maxTS time.Time, err error) {
	row := g.conn.QueryRow(ctx, "SELECT count(), min(timestamp), max(timestamp) FROM logs.http_requests")
	if err := row.Scan(&count, &minTS, &maxTS); err != nil {
		return 0, time.Time{}, time.Time{}, fmt.Errorf("read extent: %w", err)
	}
	return count, minTS, maxTS, nil
}

// seed writes seedDays of history if the table holds less than an hour of
// data, and returns where the live stream should continue from.
func (g *generator) seed(ctx context.Context, seedDays int) (time.Time, error) {
	now := time.Now().UTC().Truncate(time.Second)
	count, minTS, maxTS, err := g.extent(ctx)
	if err != nil {
		return time.Time{}, err
	}
	if count > 0 && maxTS.Sub(minTS) >= time.Hour {
		g.logger.Info("source table already seeded, skipping seed",
			slog.Uint64("rows", count), slog.Time("from", minTS), slog.Time("to", maxTS))
		return resumeFrom(maxTS, now), nil
	}

	end := now
	if count > 0 && minTS.Before(end) {
		end = minTS.Truncate(time.Second)
	}
	start := now.Add(-time.Duration(seedDays) * 24 * time.Hour)
	hist := historicalIncidents(now)
	g.logger.Info("seeding", slog.Int("days", seedDays), slog.Int("rps", g.rps),
		slog.Time("from", start), slog.Time("to", end))

	began := time.Now()
	var total uint64
	for from := start; from.Before(end); {
		to := minTime(from.Add(24*time.Hour), end)
		n, err := g.insert(ctx, from, to, active(hist, from, to))
		if err != nil {
			return time.Time{}, fmt.Errorf("seed %s..%s: %w", from.Format(time.RFC3339), to.Format(time.RFC3339), err)
		}
		total += n
		g.logger.Debug("seeded chunk", slog.Time("from", from), slog.Time("to", to), slog.Uint64("rows", n))
		from = to
	}
	g.logger.Info("seed complete", slog.Uint64("rows", total), slog.String("took", time.Since(began).Round(time.Millisecond).String()))

	if count > 0 {
		return resumeFrom(maxTS, now), nil
	}
	return end, nil
}

// resumeFrom continues after the newest row, filling at most one hour of gap.
func resumeFrom(maxTS, now time.Time) time.Time {
	next := maxTS.Truncate(time.Second).Add(time.Second)
	return maxTime(next, now.Add(-time.Hour))
}

// live inserts rows every second for [cursor, now) until ctx is done.
func (g *generator) live(ctx context.Context, cursor time.Time) error {
	g.logger.Info("live stream started", slog.Time("from", cursor), slog.Int("rps", g.rps))
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var rows uint64
	lastLog := time.Now()
	for {
		select {
		case <-ctx.Done():
			g.logger.Info("datagen stopping")
			return nil
		case <-ticker.C:
		}
		to := time.Now().UTC().Truncate(time.Second)
		if !to.After(cursor) {
			continue
		}
		to = minTime(to, cursor.Add(time.Hour))
		n, err := g.insert(ctx, cursor, to, g.activeIncidents(cursor, to))
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			g.logger.Error("live insert failed, will retry", slog.Any("err", err))
			continue
		}
		rows += n
		cursor = to
		if time.Since(lastLog) >= time.Minute {
			g.logger.Info("live stream", slog.Uint64("rows_last_period", rows), slog.Time("until", cursor))
			rows, lastLog = 0, time.Now()
		}
	}
}

// insert writes rps rows per second spread over [from, to).
func (g *generator) insert(ctx context.Context, from, to time.Time, incidents []incident) (uint64, error) {
	n := uint64(g.rps) * uint64(to.Sub(from).Milliseconds()) / 1000 //nolint:gosec // rps and span are positive
	if n == 0 {
		return 0, nil
	}
	if err := g.conn.Exec(ctx, buildInsert(from, to, n, incidents)); err != nil {
		return 0, err
	}
	return n, nil
}

func (g *generator) activeIncidents(from, to time.Time) []incident {
	var out []incident
	for _, s := range g.schedules {
		out = append(out, s.occurrences(from, to)...)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return append(out, active(g.manual, from, to)...)
}

func active(incidents []incident, from, to time.Time) []incident {
	var out []incident
	for _, inc := range incidents {
		if inc.overlaps(from, to) {
			out = append(out, inc)
		}
	}
	return out
}

func (g *generator) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /incident", g.handleIncident)
	mux.HandleFunc("GET /incidents", func(w http.ResponseWriter, _ *http.Request) {
		now := time.Now().UTC()
		writeJSON(w, http.StatusOK, map[string]any{"active": g.activeIncidents(now, now.Add(time.Second))})
	})
	return mux
}

// handleIncident: POST /incident?service=&kind=errors|latency&rate=&duration=
func (g *generator) handleIncident(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	value, err := strconv.ParseFloat(q.Get("rate"), 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "rate: must be a number"})
		return
	}
	d, err := time.ParseDuration(q.Get("duration"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "duration: must be a Go duration, e.g. 10m"})
		return
	}
	if err := validateIncident(q.Get("service"), q.Get("kind"), value, d); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	now := time.Now().UTC()
	inc := incident{Service: q.Get("service"), Kind: q.Get("kind"), Value: value, Start: now, End: now.Add(d)}
	g.mu.Lock()
	g.manual = append(active(g.manual, now, now.Add(time.Second)), inc)
	g.mu.Unlock()
	g.logger.Info("incident started", slog.String("service", inc.Service), slog.String("kind", inc.Kind),
		slog.Float64("rate", inc.Value), slog.Time("until", inc.End))
	writeJSON(w, http.StatusCreated, inc)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
