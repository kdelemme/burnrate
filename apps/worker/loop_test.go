package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestLoopRunsImmediatelyAndStopsAfterInFlightCycle(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	finished := make(chan struct{})
	l := newLoop(time.Hour, func(ctx context.Context, _ time.Time) error {
		calls.Add(1)
		<-release
		if ctx.Err() != nil {
			t.Error("cycle context cancelled by shutdown")
		}
		return nil
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	ctx, cancel := context.WithCancel(context.Background())
	go func() { l.run(ctx); close(finished) }()

	for calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-finished:
		t.Fatal("loop returned before the in-flight cycle finished")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	<-finished

	if status, body := l.health(); status != http.StatusOK || body.LastSuccessAt == nil {
		t.Errorf("health = %d %+v, want 200 with lastSuccessAt", status, body)
	}
}

func TestHealthStaleAfterFailures(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := newLoop(time.Minute, func(context.Context, time.Time) error { return errors.New("boom") },
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	l.now = func() time.Time { return now }
	l.started = now
	l.runCycle(context.Background())

	if status, body := l.health(); status != http.StatusOK || body.LastError != "boom" {
		t.Errorf("fresh failure: health = %d %+v, want 200 with lastError", status, body)
	}
	now = now.Add(4 * time.Minute)
	if status, body := l.health(); status != http.StatusServiceUnavailable || body.Status != "stale" {
		t.Errorf("stale: health = %d %+v, want 503 stale", status, body)
	}
}
