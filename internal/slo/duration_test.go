package slo

import (
	"testing"
	"time"
)

func TestParseWindow(t *testing.T) {
	tests := []struct {
		typ     TimeWindowType
		in      string
		seconds int64
		wantErr bool
	}{
		{TimeWindowRolling, "1d", daySeconds, false},
		{TimeWindowRolling, "7d", 7 * daySeconds, false},
		{TimeWindowRolling, "30d", 30 * daySeconds, false},
		{TimeWindowRolling, "90d", 90 * daySeconds, false},
		{TimeWindowRolling, "1w", 7 * daySeconds, false},
		{TimeWindowRolling, "4w", 28 * daySeconds, false},
		{TimeWindowRolling, "12w", 84 * daySeconds, false},
		{TimeWindowRolling, "13w", 0, true}, // 91 days
		{TimeWindowRolling, "91d", 0, true},
		{TimeWindowRolling, "0d", 0, true},
		{TimeWindowRolling, "-1d", 0, true},
		{TimeWindowRolling, "+7d", 0, true},
		{TimeWindowRolling, "07d", 0, true},
		{TimeWindowRolling, "1M", 0, true},
		{TimeWindowRolling, "24h", 0, true},
		{TimeWindowRolling, "d", 0, true},
		{TimeWindowRolling, "", 0, true},
		{TimeWindowRolling, "1.5d", 0, true},
		{TimeWindowCalendarAligned, "1w", 7 * daySeconds, false},
		{TimeWindowCalendarAligned, "1M", 0, false},
		{TimeWindowCalendarAligned, "2w", 0, true},
		{TimeWindowCalendarAligned, "30d", 0, true},
		{TimeWindowCalendarAligned, "1m", 0, true},
		{TimeWindowType("sliding"), "30d", 0, true},
	}
	for _, tt := range tests {
		t.Run(string(tt.typ)+"/"+tt.in, func(t *testing.T) {
			w, err := ParseWindow(tt.typ, tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseWindow(%q, %q) = %+v, want error", tt.typ, tt.in, w)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseWindow(%q, %q): %v", tt.typ, tt.in, err)
			}
			if w.Seconds != tt.seconds || w.Duration != tt.in || w.Type != tt.typ {
				t.Errorf("ParseWindow(%q, %q) = %+v, want seconds %d", tt.typ, tt.in, w, tt.seconds)
			}
		})
	}
}

func TestParseSlice(t *testing.T) {
	valid := map[string]time.Duration{
		"1m": time.Minute, "2m": 2 * time.Minute, "5m": 5 * time.Minute, "10m": 10 * time.Minute,
		"15m": 15 * time.Minute, "30m": 30 * time.Minute, "1h": time.Hour,
	}
	for in, want := range valid {
		got, err := ParseSlice(in)
		if err != nil || got != want {
			t.Errorf("ParseSlice(%q) = %v, %v; want %v", in, got, err, want)
		}
		if back := FormatSlice(uint32(got.Seconds())); back != in {
			t.Errorf("FormatSlice(%v) = %q, want %q", got, back, in)
		}
	}
	for _, in := range []string{"", "30s", "3m", "7m", "20m", "45m", "2h", "1d", "60s", "1M"} {
		if got, err := ParseSlice(in); err == nil {
			t.Errorf("ParseSlice(%q) = %v, want error", in, got)
		}
	}
}
