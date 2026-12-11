package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"slo-clickhouse/internal/rollup"
)

type fakeEngine struct {
	stats rollup.Stats
	err   error
	calls int
}

func (f *fakeEngine) RunCycle(context.Context, time.Time) (rollup.Stats, error) {
	f.calls++
	return f.stats, f.err
}

func TestRollupCycle(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := &fakeEngine{stats: rollup.Stats{SLOs: 2, LiveSLOs: 2}}
	cycle := rollupCycle(eng, logger)
	if err := cycle(context.Background(), time.Now()); err != nil || eng.calls != 1 {
		t.Errorf("cycle = %v, calls %d", err, eng.calls)
	}
	eng.err = rollup.ErrCycleInProgress
	if err := cycle(context.Background(), time.Now()); err != nil {
		t.Errorf("in-progress cycle should skip the tick, got %v", err)
	}
	eng.err = errors.New("clickhouse down")
	if err := cycle(context.Background(), time.Now()); err == nil {
		t.Error("cycle failure should be returned to the loop")
	}
}
