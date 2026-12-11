// Package slo holds the SLO domain: the definition model, window parsing,
// static validation, the definitions service and the indicator preview.
package slo

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// TimeWindowType is how the SLO window moves over time.
type TimeWindowType string

// Time window types.
const (
	TimeWindowRolling         TimeWindowType = "rolling"
	TimeWindowCalendarAligned TimeWindowType = "calendarAligned"
)

// Valid reports whether t is a known window type.
func (t TimeWindowType) Valid() bool {
	return t == TimeWindowRolling || t == TimeWindowCalendarAligned
}

// BudgetingMethod is how the error budget is counted.
type BudgetingMethod string

// Budgeting methods.
const (
	BudgetingOccurrences BudgetingMethod = "occurrences"
	BudgetingTimeslices  BudgetingMethod = "timeslices"
)

// Valid reports whether m is a known budgeting method.
func (m BudgetingMethod) Valid() bool {
	return m == BudgetingOccurrences || m == BudgetingTimeslices
}

// SLO is a service level objective definition (doc "SLO definition model").
// ID, Revision, CreatedAt and UpdatedAt are owned by the service and ignored
// on input.
type SLO struct {
	ID              uuid.UUID       `json:"id"`
	Revision        uint32          `json:"revision"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	Indicator       Indicator       `json:"indicator"`
	Objective       Objective       `json:"objective"`
	TimeWindow      TimeWindow      `json:"timeWindow"`
	BudgetingMethod BudgetingMethod `json:"budgetingMethod"`
	CreatedAt       time.Time       `json:"createdAt"`
	UpdatedAt       time.Time       `json:"updatedAt"`
	// Status is read-only runtime state attached by the API; it is not
	// stored and is dropped from input by Normalize.
	Status *Status `json:"status,omitempty"`
}

// Status is the read-only runtime state of an SLO in API responses.
type Status struct {
	Rollup *RollupStatus `json:"rollup,omitempty"`
}

// RollupStatus is the rollup progress of the SLO's current revision.
type RollupStatus struct {
	Revision uint32 `json:"revision"`
	// ProcessedUntil is the exclusive end of the rolled-up range; nil until
	// the worker has started the revision's backfill.
	ProcessedUntil *time.Time `json:"processedUntil"`
	// BackfillComplete is set once the backfill reached the live edge.
	BackfillComplete bool `json:"backfillComplete"`
}

// Indicator defines good and total events from SQL fragments over a source
// table. Changing any indicator field bumps the SLO revision.
type Indicator struct {
	Source Source `json:"source"`
	// Filter is an optional boolean SQL expression applied to good and total.
	Filter string `json:"filter"`
	// Good is a boolean SQL expression, counted only within Total.
	Good string `json:"good"`
	// Total is a boolean SQL expression selecting the events that count.
	Total string `json:"total"`
}

// Source is the table an indicator reads.
type Source struct {
	// Table is db.table; db must be in the source-database allowlist.
	Table string `json:"table"`
	// TimestampField is a DateTime or DateTime64 column of Table.
	TimestampField string `json:"timestampField"`
}

// Equal reports whether two indicators select the same events. Any
// difference requires a new revision and a backfill.
func (a Indicator) Equal(b Indicator) bool {
	return a == b
}

// Objective is the SLO target and, for timeslices, the per-slice settings.
type Objective struct {
	// Target is the share of good events (or good slices), in (0, 1).
	Target float64 `json:"target"`
	// Timeslice is required for timeslices budgeting and forbidden otherwise.
	Timeslice *Timeslice `json:"timeslice,omitempty"`
}

// Timeslice holds the timeslices budgeting settings.
type Timeslice struct {
	// Target is the share of good events for a slice to be good, in (0, 1].
	Target float64 `json:"target"`
	// Window is the slice length, e.g. "1m" (see ParseSlice).
	Window string `json:"window"`
}

// TimeWindow is the SLO window.
type TimeWindow struct {
	Type     TimeWindowType `json:"type"`
	Duration string         `json:"duration"`
}

// Normalize trims surrounding whitespace from every user-entered string so
// that whitespace-only edits neither fail validation differently nor bump the
// revision. It also drops the read-only Status.
func (s SLO) Normalize() SLO {
	s.Status = nil // read-only
	s.Name = strings.TrimSpace(s.Name)
	s.Description = strings.TrimSpace(s.Description)
	s.Indicator = s.Indicator.Normalize()
	s.TimeWindow.Type = TimeWindowType(strings.TrimSpace(string(s.TimeWindow.Type)))
	s.TimeWindow.Duration = strings.TrimSpace(s.TimeWindow.Duration)
	s.BudgetingMethod = BudgetingMethod(strings.TrimSpace(string(s.BudgetingMethod)))
	if s.Objective.Timeslice != nil {
		ts := *s.Objective.Timeslice
		ts.Window = strings.TrimSpace(ts.Window)
		s.Objective.Timeslice = &ts
	}
	return s
}

// Normalize trims surrounding whitespace from every indicator field.
func (a Indicator) Normalize() Indicator {
	a.Source.Table = strings.TrimSpace(a.Source.Table)
	a.Source.TimestampField = strings.TrimSpace(a.Source.TimestampField)
	a.Filter = strings.TrimSpace(a.Filter)
	a.Good = strings.TrimSpace(a.Good)
	a.Total = strings.TrimSpace(a.Total)
	return a
}

// ErrNotFound is returned when an SLO does not exist or is deleted.
var ErrNotFound = errors.New("slo not found")

// FieldError is one validation failure. Field is a JSON path into the
// definition, e.g. "indicator.good" or "objective.target".
type FieldError struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Field error codes.
const (
	CodeRequired        = "required"
	CodeTooLong         = "too_long"
	CodeOutOfRange      = "out_of_range"
	CodeInvalidValue    = "invalid_value"
	CodeNotAllowed      = "not_allowed"
	CodeNotSupportedYet = "not_supported_yet"
	CodeQueryFailed     = "query_failed"
)

// ValidationError carries every field error of a rejected definition.
type ValidationError struct {
	Fields []FieldError
}

func (e *ValidationError) Error() string {
	if len(e.Fields) == 0 {
		return "validation failed"
	}
	parts := make([]string, len(e.Fields))
	for i, f := range e.Fields {
		parts[i] = f.Field + ": " + f.Message
	}
	return "validation failed: " + strings.Join(parts, "; ")
}

// PreviewResult is the last-hour good/total of an indicator. SLI is nil when
// there were no events.
type PreviewResult struct {
	Good  uint64   `json:"good"`
	Total uint64   `json:"total"`
	SLI   *float64 `json:"sli"`
}

// NewPreviewResult computes the SLI from good and total.
func NewPreviewResult(good, total uint64) PreviewResult {
	r := PreviewResult{Good: good, Total: total}
	if total > 0 {
		sli := float64(good) / float64(total)
		r.SLI = &sli
	}
	return r
}
