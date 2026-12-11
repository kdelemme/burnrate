package query

import (
	"fmt"
	"time"
)

// MaxPoints bounds the number of timeseries points (buckets) per response.
const MaxPoints = 1000

// Steps are the allowed timeseries bucket sizes, ascending. All divide 24h,
// so buckets align to UTC midnight and divide every whole-day window.
var Steps = []time.Duration{
	time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	time.Hour,
	6 * time.Hour,
	24 * time.Hour,
}

var stepNames = map[time.Duration]string{
	time.Minute:      "1m",
	5 * time.Minute:  "5m",
	15 * time.Minute: "15m",
	time.Hour:        "1h",
	6 * time.Hour:    "6h",
	24 * time.Hour:   "1d",
}

// ParseStep parses an explicit step: one of 1m, 5m, 15m, 1h, 6h, 1d.
func ParseStep(s string) (time.Duration, error) {
	for d, name := range stepNames {
		if name == s {
			return d, nil
		}
	}
	return 0, fmt.Errorf("step must be one of 1m, 5m, 15m, 1h, 6h, 1d, got %q", s)
}

// FormatStep is the inverse of ParseStep. Other durations are formatted as Go
// durations.
func FormatStep(d time.Duration) string {
	if s, ok := stepNames[d]; ok {
		return s
	}
	return d.String()
}

// StepOptions constrain PickStep.
type StepOptions struct {
	// Requested is an explicit step (from the `step` parameter); 0 picks one
	// automatically.
	Requested time.Duration
	// Slice, when set, requires the step to be a multiple of the timeslice
	// length (timeslices budgeting, Phase 6).
	Slice time.Duration
}

// PickStep returns the timeseries step for the range [from, to) and an SLO
// window of windowSec seconds: the smallest allowed step that divides the
// window (so the rolling frame is a whole number of buckets), is a multiple
// of opts.Slice when set, and gives at most MaxPoints buckets over the range.
// An explicit opts.Requested step must meet the same constraints.
// windowSec ≤ 0 skips the divisibility check (calendar months, whose rolling
// frame is the period rather than a fixed number of buckets).
// Constraint violations are *ParamError.
func PickStep(from, to time.Time, windowSec int64, opts StepOptions) (time.Duration, error) {
	if !to.After(from) {
		return 0, &ParamError{Field: "from", Code: CodeInvalidRange, Message: "from must be before to"}
	}
	fits := func(step time.Duration) error {
		sec := int64(step / time.Second)
		if windowSec > 0 && windowSec%sec != 0 {
			return fmt.Errorf("step %s does not divide the SLO window", FormatStep(step))
		}
		if opts.Slice > 0 && step%opts.Slice != 0 {
			return fmt.Errorf("step %s is not a multiple of the %s timeslice", FormatStep(step), opts.Slice)
		}
		if n := PointCount(from, to, step); n > MaxPoints {
			return fmt.Errorf("step %s gives %d points over the range; at most %d are allowed", FormatStep(step), n, MaxPoints)
		}
		return nil
	}
	if opts.Requested != 0 {
		if _, ok := stepNames[opts.Requested]; !ok {
			return 0, &ParamError{Field: "step", Code: CodeInvalidValue,
				Message: fmt.Sprintf("step must be one of 1m, 5m, 15m, 1h, 6h, 1d, got %s", opts.Requested)}
		}
		if err := fits(opts.Requested); err != nil {
			return 0, &ParamError{Field: "step", Code: CodeInvalidValue, Message: err.Error()}
		}
		return opts.Requested, nil
	}
	for _, step := range Steps {
		if fits(step) == nil {
			return step, nil
		}
	}
	return 0, &ParamError{Field: "from", Code: CodeInvalidRange,
		Message: fmt.Sprintf("range is too long: no step gives at most %d points", MaxPoints)}
}

// AlignDown truncates t to a multiple of step since the Unix epoch, matching
// ClickHouse's toStartOfInterval(ts, INTERVAL step SECOND).
func AlignDown(t time.Time, step time.Duration) time.Time {
	sec := int64(step / time.Second)
	u := t.Unix()
	m := u % sec
	if m < 0 {
		m += sec
	}
	return time.Unix(u-m, 0).UTC()
}

// PointCount is the number of step buckets starting in [AlignDown(from), to).
func PointCount(from, to time.Time, step time.Duration) int {
	first := AlignDown(from, step)
	if !to.After(first) {
		return 0
	}
	span := to.Sub(first)
	n := span / step
	if span%step != 0 {
		n++
	}
	return int(n)
}
