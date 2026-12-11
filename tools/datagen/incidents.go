package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Services written by the generator. Incident services are checked against
// this list, which also keeps generated SQL free of user-supplied strings.
var services = []string{"api", "checkout", "search"}

// Incident kinds.
const (
	kindErrors  = "errors"  // value = 5xx rate in (0, 1]
	kindLatency = "latency" // value = latency multiplier in [1, 100]
)

// incident is a concrete time range during which one service misbehaves.
type incident struct {
	Service string    `json:"service"`
	Kind    string    `json:"kind"`
	Value   float64   `json:"rate"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
}

func (i incident) overlaps(from, to time.Time) bool {
	return i.Start.Before(to) && i.End.After(from)
}

func validateIncident(service, kind string, value float64, d time.Duration) error {
	var errs []error
	if !slices.Contains(services, service) {
		errs = append(errs, fmt.Errorf("service must be one of %v", services))
	}
	switch kind {
	case kindErrors:
		if value <= 0 || value > 1 {
			errs = append(errs, errors.New("errors rate must be in (0, 1]"))
		}
	case kindLatency:
		if value < 1 || value > 100 {
			errs = append(errs, errors.New("latency rate (multiplier) must be in [1, 100]"))
		}
	default:
		errs = append(errs, fmt.Errorf("kind must be %q or %q", kindErrors, kindLatency))
	}
	if d < time.Second || d > 24*time.Hour {
		errs = append(errs, errors.New("duration must be between 1s and 24h"))
	}
	return errors.Join(errs...)
}

// schedule is a recurring incident from DATAGEN_INCIDENTS, aligned to the Unix
// epoch: active during [k*every, k*every + duration) for every integer k.
type schedule struct {
	Service  string
	Kind     string
	Value    float64
	Duration time.Duration
	Every    time.Duration
}

// occurrences returns the concrete incidents of s overlapping [from, to).
func (s schedule) occurrences(from, to time.Time) []incident {
	every := s.Every.Milliseconds()
	first := (from.Add(-s.Duration).UnixMilli() / every) * every
	var out []incident
	for start := first; start < to.UnixMilli(); start += every {
		inc := incident{
			Service: s.Service, Kind: s.Kind, Value: s.Value,
			Start: time.UnixMilli(start).UTC(), End: time.UnixMilli(start).UTC().Add(s.Duration),
		}
		if inc.overlaps(from, to) {
			out = append(out, inc)
		}
	}
	return out
}

// parseSchedules parses a comma-separated list of
// service:kind:rate:duration@everyInterval, e.g. "checkout:errors:0.2:10m@every6h".
func parseSchedules(s string) ([]schedule, error) {
	var out []schedule
	for item := range strings.SplitSeq(s, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		spec, every, ok := strings.Cut(item, "@every")
		if !ok {
			return nil, fmt.Errorf("incident %q: missing @every<interval>", item)
		}
		parts := strings.Split(spec, ":")
		if len(parts) != 4 {
			return nil, fmt.Errorf("incident %q: want service:kind:rate:duration@every<interval>", item)
		}
		value, err := strconv.ParseFloat(parts[2], 64)
		if err != nil {
			return nil, fmt.Errorf("incident %q: rate: %w", item, err)
		}
		d, err := time.ParseDuration(parts[3])
		if err != nil {
			return nil, fmt.Errorf("incident %q: duration: %w", item, err)
		}
		e, err := time.ParseDuration(every)
		if err != nil {
			return nil, fmt.Errorf("incident %q: interval: %w", item, err)
		}
		if err := validateIncident(parts[0], parts[1], value, d); err != nil {
			return nil, fmt.Errorf("incident %q: %w", item, err)
		}
		if e <= d {
			return nil, fmt.Errorf("incident %q: interval must be longer than the duration", item)
		}
		out = append(out, schedule{Service: parts[0], Kind: parts[1], Value: value, Duration: d, Every: e})
	}
	return out, nil
}

// historicalIncidents are baked into the seed so charts are not flat. Offsets
// are relative to the seed end (now).
func historicalIncidents(seedEnd time.Time) []incident {
	const day = 24 * time.Hour
	defs := []struct {
		service, kind string
		value         float64
		ago, duration time.Duration
	}{
		{"api", kindErrors, 0.1, 3 * time.Hour, 10 * time.Minute},
		{"checkout", kindErrors, 0.08, 2*day + 6*time.Hour, 45 * time.Minute},
		{"api", kindErrors, 0.02, 5 * day, 2 * time.Hour},
		{"search", kindLatency, 5, 9*day + 3*time.Hour, time.Hour},
		{"checkout", kindLatency, 3, 13 * day, 90 * time.Minute},
		{"api", kindErrors, 0.3, 20 * day, 15 * time.Minute},
		{"checkout", kindErrors, 0.15, 27*day + 12*time.Hour, 30 * time.Minute},
		{"search", kindErrors, 0.05, 33 * day, time.Hour},
	}
	out := make([]incident, 0, len(defs))
	for _, d := range defs {
		start := seedEnd.Add(-d.ago).Truncate(time.Minute)
		out = append(out, incident{Service: d.service, Kind: d.kind, Value: d.value, Start: start, End: start.Add(d.duration)})
	}
	return out
}
