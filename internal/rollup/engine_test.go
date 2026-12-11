package rollup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"slo-clickhouse/internal/slo"
	"slo-clickhouse/internal/store"
)

// fakeClock is a manually advanced clock shared by the engine and the fake
// computer (which "spends" time per chunk).
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type fakeDefs struct {
	items []slo.SLO
	err   error
}

func (f *fakeDefs) List(context.Context) ([]slo.SLO, error) {
	return append([]slo.SLO(nil), f.items...), f.err
}

type fakeWM struct {
	mu      sync.Mutex
	m       map[store.WatermarkKey]store.Watermark
	upserts []store.Watermark
	getErr  error
}

func newFakeWM() *fakeWM { return &fakeWM{m: map[store.WatermarkKey]store.Watermark{}} }

func (f *fakeWM) Get(_ context.Context, id uuid.UUID, rev uint32) (store.Watermark, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	wm, ok := f.m[store.WatermarkKey{SLOID: id, Revision: rev}]
	return wm, ok, f.getErr
}

func (f *fakeWM) GetAll(context.Context) (map[store.WatermarkKey]store.Watermark, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.m), f.getErr
}

func (f *fakeWM) Upsert(_ context.Context, wm store.Watermark) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if prev, ok := f.m[wm.Key()]; ok && !wm.UpdatedAt.After(prev.UpdatedAt) {
		return fmt.Errorf("version %s not after %s", wm.UpdatedAt, prev.UpdatedAt)
	}
	f.m[wm.Key()] = wm
	f.upserts = append(f.upserts, wm)
	return nil
}

func (f *fakeWM) set(wm store.Watermark) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.m[wm.Key()] = wm
}

func (f *fakeWM) get(id uuid.UUID, rev uint32) store.Watermark {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.m[store.WatermarkKey{SLOID: id, Revision: rev}]
}

type computeCall struct {
	id       uuid.UUID
	rev      uint32
	from, to time.Time
}

type fakeComp struct {
	mu     sync.Mutex
	clock  *fakeClock
	cost   time.Duration
	calls  []computeCall
	fail   map[uuid.UUID]error
	during func(computeCall) // runs inside Compute
}

func (f *fakeComp) Compute(_ context.Context, def slo.SLO, from, to time.Time) (int, error) {
	c := computeCall{id: def.ID, rev: def.Revision, from: from, to: to}
	f.mu.Lock()
	f.calls = append(f.calls, c)
	during := f.during
	err := f.fail[def.ID]
	f.mu.Unlock()
	if during != nil {
		during(c)
	}
	if f.clock != nil {
		f.clock.Advance(f.cost)
	}
	if err != nil {
		return 0, err
	}
	return int(to.Sub(from) / time.Minute), nil
}

func (f *fakeComp) callsFor(id uuid.UUID) []computeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []computeCall
	for _, c := range f.calls {
		if c.id == id {
			out = append(out, c)
		}
	}
	return out
}

func testSLO(n int, window string) slo.SLO {
	s := docSLO()
	s.ID = uuid.MustParse(fmt.Sprintf("01900000-0000-7000-8000-%012d", n))
	s.Name = fmt.Sprintf("slo-%d", n)
	s.TimeWindow.Duration = window
	return s
}

var t0 = time.Date(2026, 12, 11, 12, 0, 30, 0, time.UTC)

type harness struct {
	clock *fakeClock
	defs  *fakeDefs
	wm    *fakeWM
	comp  *fakeComp
	eng   *Engine
}

func newHarness(cfg Config, defs ...slo.SLO) *harness {
	h := &harness{clock: &fakeClock{t: t0}, defs: &fakeDefs{items: defs}, wm: newFakeWM()}
	h.comp = &fakeComp{clock: h.clock, fail: map[uuid.UUID]error{}}
	h.eng = NewEngine(h.defs, h.wm, h.comp, cfg,
		WithClock(h.clock.Now), WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
	return h
}

func defaultCfg() Config {
	return Config{
		Delay: time.Minute, Overlap: 5 * time.Minute,
		BackfillChunk: 24 * time.Hour, BackfillBudget: 40 * time.Second, RawRetention: 35 * 24 * time.Hour,
	}
}

func (h *harness) run(t *testing.T, now time.Time) Stats {
	t.Helper()
	st, err := h.eng.RunCycle(context.Background(), now)
	if err != nil {
		t.Fatalf("RunCycle: %v", err)
	}
	return st
}

func TestLiveRange(t *testing.T) {
	at := func(hm string) time.Time {
		v, _ := time.Parse("2006-01-02 15:04:05", "2026-12-11 "+hm)
		return v
	}
	for name, tc := range map[string]struct {
		until, now       time.Time
		delay, overlap   time.Duration
		wantFrom, wantTo time.Time
		empty            bool
	}{
		"overlap and delay": {at("10:05:00"), at("10:07:30"), time.Minute, 5 * time.Minute, at("10:00:00"), at("10:06:00"), false},
		"truncates now":     {at("10:05:00"), at("10:06:59"), time.Minute, 0, at("10:05:00"), at("10:05:00"), true},
		"at the edge":       {at("10:06:00"), at("10:07:10"), time.Minute, 0, at("10:06:00"), at("10:06:00"), true},
		"edge behind":       {at("10:06:00"), at("10:06:10"), time.Minute, 0, at("10:06:00"), at("10:05:00"), true},
		"unaligned watermark": {at("10:05:30"), at("10:10:00"), 2 * time.Minute, 90 * time.Second,
			at("10:04:00"), at("10:08:00"), false},
	} {
		t.Run(name, func(t *testing.T) {
			from, to := LiveRange(tc.until, tc.now, tc.delay, tc.overlap)
			if !from.Equal(tc.wantFrom) || !to.Equal(tc.wantTo) || from.Before(to) == tc.empty {
				t.Errorf("LiveRange = [%s, %s), want [%s, %s) empty=%v", from, to, tc.wantFrom, tc.wantTo, tc.empty)
			}
		})
	}
}

func TestBackfillStart(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 34, 56, 0, time.UTC)
	day := 24 * time.Hour
	for name, tc := range map[string]struct {
		window    string
		retention time.Duration
		want      time.Time
	}{
		"30d window, 35d retention": {"30d", 35 * day, time.Date(2026, 11, 10, 12, 34, 0, 0, time.UTC)},
		"30d window, 7d retention":  {"30d", 7 * day, time.Date(2026, 12, 4, 12, 34, 0, 0, time.UTC)},
		"4w window":                 {"4w", 90 * day, time.Date(2026, 11, 12, 12, 34, 0, 0, time.UTC)},
		"1d window":                 {"1d", 35 * day, time.Date(2026, 12, 9, 12, 34, 0, 0, time.UTC)},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := BackfillStart(testSLO(1, tc.window), now, tc.retention)
			if err != nil || !got.Equal(tc.want) {
				t.Errorf("BackfillStart = %s, %v; want %s", got, err, tc.want)
			}
		})
	}
	cal := testSLO(1, "1M")
	cal.TimeWindow.Type = slo.TimeWindowCalendarAligned
	if _, err := BackfillStart(cal, now, 35*day); err == nil {
		t.Error("calendar window: want not-supported error until Phase 6")
	}
}

func TestLiveIncrement(t *testing.T) {
	def := testSLO(1, "30d")
	h := newHarness(defaultCfg(), def)
	until := time.Date(2026, 12, 11, 11, 57, 0, 0, time.UTC)
	h.wm.set(store.Watermark{SLOID: def.ID, Revision: 1, ProcessedUntil: until, BackfillComplete: true, UpdatedAt: t0.Add(-time.Minute)})

	st := h.run(t, t0) // now 12:00:30 → edge 11:59
	calls := h.comp.callsFor(def.ID)
	wantFrom, wantTo := time.Date(2026, 12, 11, 11, 52, 0, 0, time.UTC), time.Date(2026, 12, 11, 11, 59, 0, 0, time.UTC)
	if len(calls) != 1 || !calls[0].from.Equal(wantFrom) || !calls[0].to.Equal(wantTo) {
		t.Fatalf("calls = %+v, want one [%s, %s)", calls, wantFrom, wantTo)
	}
	if st.LiveSLOs != 1 || st.LiveRows != 7 || st.BackfillStarted != 0 || st.Errors != 0 {
		t.Errorf("stats = %+v", st)
	}
	wm := h.wm.get(def.ID, 1)
	if !wm.ProcessedUntil.Equal(wantTo) || !wm.BackfillComplete || !wm.UpdatedAt.After(t0.Add(-time.Minute)) {
		t.Errorf("watermark = %+v", wm)
	}

	// Next minute: the overlap recomputes the last 5 minutes plus the new one.
	h.run(t, t0.Add(time.Minute))
	calls = h.comp.callsFor(def.ID)
	if c := calls[len(calls)-1]; !c.from.Equal(wantTo.Add(-5*time.Minute)) || !c.to.Equal(wantTo.Add(time.Minute)) {
		t.Errorf("second call = [%s, %s)", c.from, c.to)
	}
}

func TestLiveSkipsEmptyRange(t *testing.T) {
	cfg := defaultCfg()
	cfg.Overlap = 0
	def := testSLO(1, "30d")
	h := newHarness(cfg, def)
	edge := time.Date(2026, 12, 11, 11, 59, 0, 0, time.UTC)
	h.wm.set(store.Watermark{SLOID: def.ID, Revision: 1, ProcessedUntil: edge, BackfillComplete: true, UpdatedAt: t0})

	st := h.run(t, t0)
	if len(h.comp.calls) != 0 || st.LiveSkipped != 1 || st.LiveSLOs != 0 || len(h.wm.upserts) != 0 {
		t.Errorf("calls = %+v, stats = %+v, upserts = %d; want a skip", h.comp.calls, st, len(h.wm.upserts))
	}
	// A clock behind the watermark never moves it backwards.
	h.run(t, t0.Add(-10*time.Minute))
	if wm := h.wm.get(def.ID, 1); !wm.ProcessedUntil.Equal(edge) {
		t.Errorf("watermark moved backwards: %+v", wm)
	}
}

func TestBackfillChunksWithinBudget(t *testing.T) {
	cfg := defaultCfg()
	cfg.BackfillChunk = 6 * time.Hour
	cfg.BackfillBudget = 10 * time.Second
	def := testSLO(1, "1d")
	h := newHarness(cfg, def)
	h.comp.cost = 4 * time.Second // budget 10s → 3 chunks per cycle (checked before each chunk)

	start := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC) // now - 1d - 24h

	st := h.run(t, t0)
	if st.BackfillStarted != 1 || st.BackfillChunks != 3 || !st.BudgetExhausted || st.BackfillPending != 1 || st.BackfillCompleted != 0 {
		t.Errorf("cycle 1 stats = %+v", st)
	}
	wm := h.wm.get(def.ID, 1)
	if !wm.ProcessedUntil.Equal(start.Add(18*time.Hour)) || wm.BackfillComplete {
		t.Errorf("cycle 1 watermark = %+v", wm)
	}

	// Later cycles continue where the previous stopped. The edge moves with now.
	now := t0
	for i := 2; i <= 5 && !h.wm.get(def.ID, 1).BackfillComplete; i++ {
		now = now.Add(time.Minute)
		h.clock.Advance(time.Minute)
		st = h.run(t, now)
	}
	edge := truncMinute(now.Add(-time.Minute))
	wm = h.wm.get(def.ID, 1)
	if !wm.BackfillComplete || !wm.ProcessedUntil.Equal(edge) {
		t.Fatalf("watermark = %+v, want complete at %s", wm, edge)
	}
	if st.BackfillCompleted != 1 || st.BackfillPending != 0 {
		t.Errorf("final stats = %+v", st)
	}

	// Chunks are contiguous, at most 6h, and cover [start, edge) exactly.
	calls := h.comp.callsFor(def.ID)
	// 47h59m in 6h steps over three cycles; the edge moves a minute per
	// cycle, so the last chunk is the final minute.
	if len(calls) != 9 {
		t.Errorf("chunks = %d, want 9", len(calls))
	}
	cur := start
	for i, c := range calls {
		if !c.from.Equal(cur) || c.to.Sub(c.from) > 6*time.Hour || !c.to.After(c.from) {
			t.Errorf("chunk %d = [%s, %s), want from %s", i, c.from, c.to, cur)
		}
		cur = c.to
	}
	if !cur.Equal(edge) {
		t.Errorf("chunks end at %s, want %s", cur, edge)
	}

	// Once complete, the next cycle runs a live increment instead.
	h.clock.Advance(time.Minute)
	st = h.run(t, now.Add(time.Minute))
	if st.LiveSLOs != 1 || st.BackfillChunks != 0 {
		t.Errorf("after completion: stats = %+v", st)
	}
}

func TestBackfillCompletesInOneCycleWithinBudget(t *testing.T) {
	def := testSLO(1, "30d")
	h := newHarness(defaultCfg(), def)
	h.comp.cost = time.Second
	st := h.run(t, t0)
	// 30d + 24h at 24h chunks = 31 chunks (the last one 23h59m).
	if st.BackfillChunks != 31 || st.BackfillCompleted != 1 || st.BudgetExhausted || st.LiveSLOs != 0 {
		t.Errorf("stats = %+v", st)
	}
	wm := h.wm.get(def.ID, 1)
	if !wm.BackfillComplete || !wm.ProcessedUntil.Equal(truncMinute(t0.Add(-time.Minute))) {
		t.Errorf("watermark = %+v", wm)
	}
	if c := h.comp.callsFor(def.ID)[0]; !c.from.Equal(time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("first chunk from %s, want now - 30d - 24h", c.from)
	}
}

func TestRevisionChangeCreatesNewWatermark(t *testing.T) {
	def := testSLO(1, "1d")
	h := newHarness(defaultCfg(), def)
	h.run(t, t0)
	rev1 := h.wm.get(def.ID, 1)
	if !rev1.BackfillComplete {
		t.Fatalf("rev 1 watermark = %+v", rev1)
	}

	def.Revision = 2
	def.Indicator.Good = "status < 400"
	h.defs.items = []slo.SLO{def}
	h.clock.Advance(time.Minute)
	before := len(h.comp.calls)
	st := h.run(t, t0.Add(time.Minute))

	if st.BackfillStarted != 1 || st.BackfillCompleted != 1 || st.LiveSLOs != 0 {
		t.Errorf("stats = %+v", st)
	}
	rev2 := h.wm.get(def.ID, 2)
	if !rev2.BackfillComplete || !rev2.ProcessedUntil.Equal(truncMinute(t0)) {
		t.Errorf("rev 2 watermark = %+v", rev2)
	}
	if got := h.wm.get(def.ID, 1); got != rev1 {
		t.Errorf("rev 1 watermark changed: %+v → %+v", rev1, got)
	}
	for _, c := range h.comp.calls[before:] {
		if c.rev != 2 {
			t.Errorf("computed old revision: %+v", c)
		}
	}
	if c := h.comp.calls[before]; !c.from.Equal(time.Date(2026, 12, 9, 12, 1, 0, 0, time.UTC)) {
		t.Errorf("rev 2 backfill from %s, want its own start", c.from)
	}
}

func TestPerSLOErrorsDoNotStopTheCycle(t *testing.T) {
	a, b, c := testSLO(1, "1d"), testSLO(2, "1d"), testSLO(3, "1d")
	cal := testSLO(4, "1M")
	cal.TimeWindow.Type = slo.TimeWindowCalendarAligned // not supported until Phase 6
	h := newHarness(defaultCfg(), a, b, cal, c)
	h.comp.fail[b.ID] = errors.New("boom")

	st := h.run(t, t0)
	if st.Errors != 2 || st.BackfillStarted != 3 || st.BackfillCompleted != 2 || st.BackfillPending != 1 {
		t.Errorf("backfill stats = %+v", st)
	}
	for _, id := range []uuid.UUID{a.ID, c.ID} {
		if wm := h.wm.get(id, 1); !wm.BackfillComplete {
			t.Errorf("%s watermark = %+v", id, wm)
		}
	}
	if wm := h.wm.get(b.ID, 1); wm.BackfillComplete || !wm.ProcessedUntil.Equal(time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("failed SLO watermark advanced: %+v", wm)
	}

	// Live increments are isolated too.
	h.comp.fail = map[uuid.UUID]error{a.ID: errors.New("boom")}
	h.clock.Advance(time.Minute)
	st = h.run(t, t0.Add(time.Minute))
	if st.Errors != 2 || st.LiveSLOs != 1 || st.BackfillCompleted != 1 {
		t.Errorf("live stats = %+v", st)
	}
	if wm := h.wm.get(c.ID, 1); !wm.ProcessedUntil.Equal(truncMinute(t0)) {
		t.Errorf("c watermark = %+v", wm)
	}
}

func TestDeletedAndOldRevisionsAreNotProcessed(t *testing.T) {
	live := testSLO(1, "1d")
	live.Revision = 3
	deleted := testSLO(2, "1d")
	h := newHarness(defaultCfg(), live)
	edge := truncMinute(t0.Add(-2 * time.Minute))
	for _, wm := range []store.Watermark{
		{SLOID: live.ID, Revision: 3, ProcessedUntil: edge, BackfillComplete: true, UpdatedAt: t0},
		{SLOID: live.ID, Revision: 2, ProcessedUntil: edge, BackfillComplete: true, UpdatedAt: t0},
		{SLOID: deleted.ID, Revision: 1, ProcessedUntil: edge, BackfillComplete: true, UpdatedAt: t0},
	} {
		h.wm.set(wm)
	}
	st := h.run(t, t0)
	if len(h.comp.calls) != 1 || h.comp.calls[0].id != live.ID || h.comp.calls[0].rev != 3 || st.SLOs != 1 {
		t.Errorf("calls = %+v, stats = %+v", h.comp.calls, st)
	}
	for _, wm := range h.wm.upserts {
		if wm.SLOID != live.ID || wm.Revision != 3 {
			t.Errorf("upserted %+v", wm)
		}
	}
}

func TestNoOverlappingCycles(t *testing.T) {
	def := testSLO(1, "1d")
	h := newHarness(defaultCfg(), def)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	h.comp.during = func(computeCall) {
		once.Do(func() { close(entered); <-release })
	}

	done := make(chan error, 1)
	go func() {
		_, err := h.eng.RunCycle(context.Background(), t0)
		done <- err
	}()
	<-entered
	if _, err := h.eng.RunCycle(context.Background(), t0); !errors.Is(err, ErrCycleInProgress) {
		t.Errorf("concurrent RunCycle = %v, want ErrCycleInProgress", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := h.eng.RunCycle(context.Background(), t0.Add(time.Minute)); err != nil {
		t.Errorf("RunCycle after the first finished = %v", err)
	}
}

func TestConcurrentResetIsNotOverwritten(t *testing.T) {
	def := testSLO(1, "1d")
	h := newHarness(defaultCfg(), def)
	edge := truncMinute(t0.Add(-2 * time.Minute))
	h.wm.set(store.Watermark{SLOID: def.ID, Revision: 1, ProcessedUntil: edge, BackfillComplete: true, UpdatedAt: t0})

	// The API resets the watermark while the live increment is computing.
	reset := store.Watermark{SLOID: def.ID, Revision: 1, ProcessedUntil: edge.Add(-48 * time.Hour), UpdatedAt: t0.Add(time.Second)}
	h.comp.during = func(computeCall) { h.wm.set(reset); h.comp.during = nil }

	st := h.run(t, t0)
	if got := h.wm.get(def.ID, 1); got != reset {
		t.Errorf("watermark = %+v, want the reset %+v", got, reset)
	}
	if st.Errors != 0 || st.LiveSLOs != 0 {
		t.Errorf("stats = %+v", st)
	}
	// The next cycle backfills from the reset point.
	h.clock.Advance(time.Minute)
	st = h.run(t, t0.Add(time.Minute))
	if st.BackfillCompleted != 1 || !h.wm.get(def.ID, 1).BackfillComplete {
		t.Errorf("after reset: stats = %+v", st)
	}
}

func TestStepRunsBetweenLiveAndBackfill(t *testing.T) {
	done, fresh := testSLO(1, "1d"), testSLO(2, "1d")
	h := newHarness(defaultCfg(), done, fresh)
	h.wm.set(store.Watermark{SLOID: done.ID, Revision: 1, ProcessedUntil: truncMinute(t0.Add(-3 * time.Minute)), BackfillComplete: true, UpdatedAt: t0})

	var order []string
	h.comp.during = func(c computeCall) { order = append(order, "compute "+c.id.String()[len(c.id.String())-1:]) }
	h.eng = NewEngine(h.defs, h.wm, h.comp, defaultCfg(),
		WithClock(h.clock.Now), WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		WithStepAfterLive(Step{Name: "alerts", Run: func(context.Context, time.Time) error {
			order = append(order, "step")
			return errors.New("step failed")
		}}))
	st := h.run(t, t0)
	if len(order) < 3 || order[0] != "compute 1" || order[1] != "step" || order[2] != "compute 2" {
		t.Errorf("order = %v, want live, step, backfill", order)
	}
	if st.Errors != 1 || st.BackfillCompleted != 1 {
		t.Errorf("stats = %+v", st)
	}
}

func TestCycleFailsWhenDefinitionsUnreadable(t *testing.T) {
	h := newHarness(defaultCfg())
	h.defs.err = errors.New("clickhouse down")
	if _, err := h.eng.RunCycle(context.Background(), t0); err == nil {
		t.Error("want error")
	}
	h.defs.err = nil
	h.wm.getErr = errors.New("clickhouse down")
	if _, err := h.eng.RunCycle(context.Background(), t0); err == nil {
		t.Error("want error")
	}
}
