package main

import (
	"strings"
	"testing"
	"time"
)

func TestParseSchedules(t *testing.T) {
	got, err := parseSchedules(" checkout:errors:0.2:10m@every6h, api:latency:5:5m@every1h ,")
	if err != nil {
		t.Fatalf("parseSchedules: %v", err)
	}
	want := []schedule{
		{Service: "checkout", Kind: kindErrors, Value: 0.2, Duration: 10 * time.Minute, Every: 6 * time.Hour},
		{Service: "api", Kind: kindLatency, Value: 5, Duration: 5 * time.Minute, Every: time.Hour},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d schedules, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("schedule %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	for _, bad := range []string{
		"checkout:errors:0.2:10m",          // no interval
		"payments:errors:0.2:10m@every1h",  // unknown service
		"checkout:errors:2:10m@every1h",    // rate > 1
		"checkout:latency:0.5:10m@every1h", // multiplier < 1
		"checkout:errors:0.2:2h@every1h",   // duration >= interval
		"checkout:errors:x:10m@every1h",
		"checkout:boom:0.2:10m@every1h",
	} {
		if _, err := parseSchedules(bad); err == nil {
			t.Errorf("parseSchedules(%q): expected error", bad)
		}
	}
}

func TestScheduleOccurrences(t *testing.T) {
	s := schedule{Service: "api", Kind: kindErrors, Value: 0.5, Duration: 10 * time.Minute, Every: time.Hour}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	// Window starting inside an occurrence that began before it.
	got := s.occurrences(base.Add(5*time.Minute), base.Add(2*time.Hour+time.Minute))
	if len(got) != 3 {
		t.Fatalf("got %d occurrences, want 3: %+v", len(got), got)
	}
	if !got[0].Start.Equal(base) || !got[2].Start.Equal(base.Add(2*time.Hour)) {
		t.Errorf("unexpected starts: %v .. %v", got[0].Start, got[2].Start)
	}

	// Window entirely between occurrences.
	if got := s.occurrences(base.Add(20*time.Minute), base.Add(50*time.Minute)); len(got) != 0 {
		t.Errorf("expected no occurrences, got %+v", got)
	}
}

func TestBuildInsertIncidents(t *testing.T) {
	from := time.UnixMilli(1_000_000).UTC()
	to := from.Add(time.Second)
	sql := buildInsert(from, to, 10, nil)
	if !strings.Contains(sql, "0.0005 AS err_rate") || !strings.Contains(sql, "1.0 AS latency_mult") {
		t.Errorf("baseline expressions missing:\n%s", sql)
	}
	if !strings.Contains(sql, "numbers(10)") || !strings.Contains(sql, "intDiv(number * 1000, 10)") {
		t.Errorf("row spread missing:\n%s", sql)
	}

	inc := []incident{{Service: "checkout", Kind: kindErrors, Value: 0.2, Start: from, End: to}}
	sql = buildInsert(from, to, 10, inc)
	want := "multiIf(service = 'checkout' AND ts_ms >= 1000000 AND ts_ms < 1001000, 0.2, 0.0005) AS err_rate"
	if !strings.Contains(sql, want) {
		t.Errorf("incident expression missing, want %q in:\n%s", want, sql)
	}
}
