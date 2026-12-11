package slo

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Window is a parsed SLO time window.
type Window struct {
	Type TimeWindowType
	// Duration is the window as written in the definition, e.g. "30d", "1M".
	Duration string
	// Seconds is the fixed window length; 0 for calendar months (1M), whose
	// length depends on the month.
	Seconds int64
}

// Rolling-window bounds (doc "SLO definition model").
const (
	MinRollingDays = 1
	MaxRollingDays = 90
)

const daySeconds = 24 * 60 * 60

// ParseWindow parses a time window duration for its type. Rolling windows
// accept Nd (1–90 days) and Nw (whole weeks up to 90 days); calendar-aligned
// windows accept 1w and 1M only.
func ParseWindow(typ TimeWindowType, s string) (Window, error) {
	switch typ {
	case TimeWindowRolling:
		days, err := rollingDays(s)
		if err != nil {
			return Window{}, err
		}
		return Window{Type: typ, Duration: s, Seconds: int64(days) * daySeconds}, nil
	case TimeWindowCalendarAligned:
		switch s {
		case "1w":
			return Window{Type: typ, Duration: s, Seconds: 7 * daySeconds}, nil
		case "1M":
			return Window{Type: typ, Duration: s, Seconds: 0}, nil
		}
		return Window{}, fmt.Errorf("calendar-aligned window must be 1w or 1M, got %q", s)
	}
	return Window{}, fmt.Errorf("unknown time window type %q", typ)
}

func rollingDays(s string) (int, error) {
	if len(s) < 2 {
		return 0, fmt.Errorf("rolling window must look like 30d or 4w, got %q", s)
	}
	num, unit := s[:len(s)-1], s[len(s)-1]
	n, err := strconv.Atoi(num)
	if err != nil || n <= 0 || strings.HasPrefix(num, "+") || strings.HasPrefix(num, "0") {
		return 0, fmt.Errorf("rolling window must look like 30d or 4w, got %q", s)
	}
	var days int
	switch unit {
	case 'd':
		days = n
	case 'w':
		days = n * 7
	default:
		return 0, fmt.Errorf("rolling window must look like 30d or 4w, got %q", s)
	}
	if days < MinRollingDays || days > MaxRollingDays {
		return 0, fmt.Errorf("rolling window must be between %d and %d days, got %q", MinRollingDays, MaxRollingDays, s)
	}
	return days, nil
}

// allowedSlices are the timeslice sizes: multiples of 60s that divide 24h
// (doc "Timeslices budgeting" → Validation).
var allowedSlices = map[string]time.Duration{
	"1m":  time.Minute,
	"2m":  2 * time.Minute,
	"5m":  5 * time.Minute,
	"10m": 10 * time.Minute,
	"15m": 15 * time.Minute,
	"30m": 30 * time.Minute,
	"1h":  time.Hour,
}

// ParseSlice parses a timeslice window: one of 1m, 2m, 5m, 10m, 15m, 30m, 1h.
func ParseSlice(s string) (time.Duration, error) {
	if d, ok := allowedSlices[s]; ok {
		return d, nil
	}
	return 0, fmt.Errorf("timeslice window must be one of 1m, 2m, 5m, 10m, 15m, 30m, 1h, got %q", s)
}

// FormatSlice is the inverse of ParseSlice for stored slice lengths in
// seconds. Lengths outside the allowed set are formatted as Go durations.
func FormatSlice(seconds uint32) string {
	d := time.Duration(seconds) * time.Second
	for s, v := range allowedSlices {
		if v == d {
			return s
		}
	}
	return d.String()
}
