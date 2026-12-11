package query

import (
	"errors"
	"testing"
	"time"
)

const (
	day7  = int64(7 * 24 * 3600)
	day30 = int64(30 * 24 * 3600)
)

func TestPickStepAuto(t *testing.T) {
	end := time.Date(2026, 12, 11, 17, 17, 0, 0, time.UTC)
	tests := []struct {
		name   string
		span   time.Duration
		window int64
		want   time.Duration
		points int
	}{
		{"1h range", time.Hour, day30, time.Minute, 60},
		{"1000 minutes fits 1m", 1000 * time.Minute, day30, time.Minute, 1000},
		{"24h range", 24 * time.Hour, day30, 5 * time.Minute, 289},
		{"7d window default range", 7 * 24 * time.Hour, day7, 15 * time.Minute, 673},
		{"30d window default range", 30 * 24 * time.Hour, day30, time.Hour, 721},
		{"90d range", 90 * 24 * time.Hour, day30, 6 * time.Hour, 361},
		{"1y range", 365 * 24 * time.Hour, day30, 24 * time.Hour, 366},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			from := end.Add(-tt.span)
			got, err := PickStep(from, end, tt.window, StepOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("step = %s, want %s", got, tt.want)
			}
			if n := PointCount(from, end, got); n != tt.points || n > MaxPoints {
				t.Errorf("points = %d, want %d (≤ %d)", n, tt.points, MaxPoints)
			}
		})
	}
}

func TestPickStepAlignedRange(t *testing.T) {
	// An aligned 7d range at 15m is exactly 672 buckets.
	from := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	to := from.Add(7 * 24 * time.Hour)
	step, err := PickStep(from, to, day7, StepOptions{})
	if err != nil || step != 15*time.Minute {
		t.Fatalf("step = %s, %v", step, err)
	}
	if n := PointCount(from, to, step); n != 672 {
		t.Errorf("points = %d, want 672", n)
	}
}

func TestPickStepExplicit(t *testing.T) {
	to := time.Date(2026, 12, 11, 17, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		span    time.Duration
		window  int64
		opts    StepOptions
		want    time.Duration
		wantErr string // ParamError field, "" = ok
	}{
		{"valid explicit coarser than auto", 24 * time.Hour, day30, StepOptions{Requested: time.Hour}, time.Hour, ""},
		{"valid explicit 1m at limit", 1000 * time.Minute, day30, StepOptions{Requested: time.Minute}, time.Minute, ""},
		{"too many points", 1001 * time.Minute, day30, StepOptions{Requested: time.Minute}, 0, "step"},
		{"not an allowed step", 24 * time.Hour, day30, StepOptions{Requested: 2 * time.Minute}, 0, "step"},
		{"does not divide window", 24 * time.Hour, 36 * 3600, StepOptions{Requested: 24 * time.Hour}, 0, "step"},
		{"slice multiple ok", 24 * time.Hour, day30, StepOptions{Requested: 15 * time.Minute, Slice: 5 * time.Minute}, 15 * time.Minute, ""},
		{"not a slice multiple", 24 * time.Hour, day30, StepOptions{Requested: 5 * time.Minute, Slice: 10 * time.Minute}, 0, "step"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := PickStep(to.Add(-tt.span), to, tt.window, tt.opts)
			if tt.wantErr == "" {
				if err != nil || got != tt.want {
					t.Fatalf("PickStep = %s, %v; want %s", got, err, tt.want)
				}
				return
			}
			var pe *ParamError
			if !errors.As(err, &pe) || pe.Field != tt.wantErr {
				t.Fatalf("PickStep error = %v, want ParamError on %s", err, tt.wantErr)
			}
		})
	}
}

func TestPickStepDivisibilityAndSlice(t *testing.T) {
	to := time.Date(2026, 12, 11, 17, 0, 0, 0, time.UTC)
	// A 36h window is not divisible by 1d, and over 3 years the largest step
	// that divides it (6h) gives > 1000 points: no step fits.
	if _, err := PickStep(to.Add(-3*365*24*time.Hour), to, 36*3600, StepOptions{}); err == nil {
		t.Error("expected error when no step fits")
	}
	// 1h range with 10m slices: 1m and 5m are not slice multiples, 15m is not
	// either; 1h is the smallest that is.
	got, err := PickStep(to.Add(-time.Hour), to, day30, StepOptions{Slice: 10 * time.Minute})
	if err != nil || got != time.Hour {
		t.Errorf("slice-constrained step = %s, %v; want 1h", got, err)
	}
	// windowSec 0 (calendar month) skips divisibility.
	if got, err := PickStep(to.Add(-time.Hour), to, 0, StepOptions{}); err != nil || got != time.Minute {
		t.Errorf("no-window step = %s, %v", got, err)
	}
}

func TestPickStepInvalidRange(t *testing.T) {
	to := time.Date(2026, 12, 11, 17, 0, 0, 0, time.UTC)
	for _, from := range []time.Time{to, to.Add(time.Minute)} {
		var pe *ParamError
		if _, err := PickStep(from, to, day30, StepOptions{}); !errors.As(err, &pe) || pe.Field != "from" {
			t.Errorf("PickStep(%s, %s) error = %v, want ParamError on from", from, to, err)
		}
	}
	// Longer than 1000 days: nothing fits.
	if _, err := PickStep(to.Add(-1001*24*time.Hour), to, day30, StepOptions{}); err == nil {
		t.Error("expected error for a 1001-day range")
	}
}

func TestParseFormatStep(t *testing.T) {
	for _, d := range Steps {
		s := FormatStep(d)
		got, err := ParseStep(s)
		if err != nil || got != d {
			t.Errorf("ParseStep(FormatStep(%s)=%q) = %s, %v", d, s, got, err)
		}
	}
	for _, bad := range []string{"", "2m", "60s", "1d ", "24h", "1H"} {
		if _, err := ParseStep(bad); err == nil {
			t.Errorf("ParseStep(%q) accepted", bad)
		}
	}
}

func TestAlignDownAndPointCount(t *testing.T) {
	ts := time.Date(2026, 12, 11, 17, 47, 31, 0, time.UTC)
	cases := map[time.Duration]time.Time{
		time.Minute:      time.Date(2026, 12, 11, 17, 47, 0, 0, time.UTC),
		15 * time.Minute: time.Date(2026, 12, 11, 17, 45, 0, 0, time.UTC),
		6 * time.Hour:    time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC),
		24 * time.Hour:   time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC),
	}
	for step, want := range cases {
		if got := AlignDown(ts, step); !got.Equal(want) {
			t.Errorf("AlignDown(%s) = %s, want %s", step, got, want)
		}
	}
	from := time.Date(2026, 12, 11, 10, 7, 0, 0, time.UTC) // bucket 10:00 at 1h
	if n := PointCount(from, from.Add(2*time.Hour), time.Hour); n != 3 {
		t.Errorf("PointCount unaligned = %d, want 3 (10:00, 11:00, 12:00)", n)
	}
	if n := PointCount(from, from, time.Hour); n != 1 {
		t.Errorf("PointCount empty-in-bucket = %d, want 1", n)
	}
	if n := PointCount(from, from.Add(-2*time.Hour), time.Hour); n != 0 {
		t.Errorf("PointCount reversed = %d, want 0", n)
	}
}
