package main

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// cycleFunc is one worker cycle. Phase 3 plugs the rollup engine in here,
// Phase 7 the alert evaluator.
type cycleFunc func(ctx context.Context, now time.Time) error

// loop runs cycles every interval. Cycles run synchronously in the loop
// goroutine, so a slow cycle makes the ticker drop ticks instead of
// overlapping. Shutdown waits for the in-flight cycle.
type loop struct {
	interval time.Duration
	cycle    cycleFunc
	logger   *slog.Logger
	now      func() time.Time

	mu          sync.Mutex
	started     time.Time
	lastCycle   time.Time
	lastSuccess time.Time
	lastErr     string
}

func newLoop(interval time.Duration, cycle cycleFunc, logger *slog.Logger) *loop {
	return &loop{interval: interval, cycle: cycle, logger: logger, now: time.Now}
}

// run blocks until ctx is done and the in-flight cycle has finished.
func (l *loop) run(ctx context.Context) {
	l.mu.Lock()
	l.started = l.now()
	l.mu.Unlock()

	ticker := time.NewTicker(l.interval)
	defer ticker.Stop()
	for {
		l.runCycle(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (l *loop) runCycle(ctx context.Context) {
	// Detach from shutdown so an in-flight cycle completes, but bound it.
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), l.interval)
	defer cancel()

	start := l.now()
	err := l.cycle(cctx, start.UTC())
	took := l.now().Sub(start)

	l.mu.Lock()
	defer l.mu.Unlock()
	l.lastCycle = start
	if err != nil {
		l.lastErr = err.Error()
		l.logger.Error("worker cycle failed", slog.Any("err", err), slog.String("took", took.Round(time.Millisecond).String()))
		return
	}
	l.lastSuccess = start
	l.lastErr = ""
}

type healthBody struct {
	Status        string     `json:"status"`
	LastCycleAt   *time.Time `json:"lastCycleAt"`
	LastSuccessAt *time.Time `json:"lastSuccessAt"`
	LastError     string     `json:"lastError,omitempty"`
}

// health reports the last successful cycle. It is unhealthy when no cycle
// succeeded within three intervals.
func (l *loop) health() (int, healthBody) {
	l.mu.Lock()
	defer l.mu.Unlock()
	body := healthBody{Status: "ok", LastError: l.lastErr}
	if !l.lastCycle.IsZero() {
		t := l.lastCycle.UTC()
		body.LastCycleAt = &t
	}
	ref := l.started
	if !l.lastSuccess.IsZero() {
		t := l.lastSuccess.UTC()
		body.LastSuccessAt = &t
		ref = l.lastSuccess
	}
	if !ref.IsZero() && l.now().Sub(ref) > 3*l.interval {
		body.Status = "stale"
		return http.StatusServiceUnavailable, body
	}
	return http.StatusOK, body
}
