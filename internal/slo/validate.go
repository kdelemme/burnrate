package slo

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"
)

// Length limits for user-entered strings.
const (
	MaxNameLength        = 256
	MaxDescriptionLength = 4096
	MaxFragmentLength    = 4096
	MaxIdentifierLength  = 256
)

// Field paths used in FieldError.Field.
const (
	FieldName            = "name"
	FieldDescription     = "description"
	FieldIndicator       = "indicator"
	FieldSourceTable     = "indicator.source.table"
	FieldTimestampField  = "indicator.source.timestampField"
	FieldFilter          = "indicator.filter"
	FieldGood            = "indicator.good"
	FieldTotal           = "indicator.total"
	FieldObjectiveTarget = "objective.target"
	FieldTimeslice       = "objective.timeslice"
	FieldWindowType      = "timeWindow.type"
	FieldWindowDuration  = "timeWindow.duration"
	FieldBudgetingMethod = "budgetingMethod"
)

// Validate checks a definition without touching ClickHouse and returns every
// failure (nil when valid). SQL fragments are only checked for presence and
// length here; sqlguard checks their content. The input should be normalized
// (SLO.Normalize) first.
func Validate(s SLO) []FieldError {
	var errs []FieldError
	add := func(field, code, msg string) { errs = append(errs, FieldError{Field: field, Code: code, Message: msg}) }

	switch {
	case s.Name == "":
		add(FieldName, CodeRequired, "name is required")
	case utf8.RuneCountInString(s.Name) > MaxNameLength:
		add(FieldName, CodeTooLong, fmt.Sprintf("name must be at most %d characters", MaxNameLength))
	}
	if utf8.RuneCountInString(s.Description) > MaxDescriptionLength {
		add(FieldDescription, CodeTooLong, fmt.Sprintf("description must be at most %d characters", MaxDescriptionLength))
	}

	errs = append(errs, ValidateIndicator(s.Indicator)...)

	if t := s.Objective.Target; math.IsNaN(t) || t <= 0 || t >= 1 {
		add(FieldObjectiveTarget, CodeOutOfRange, "objective.target must be greater than 0 and less than 1")
	}

	windowTypeOK := false
	switch {
	case s.TimeWindow.Type == "":
		add(FieldWindowType, CodeRequired, "timeWindow.type is required")
	case !s.TimeWindow.Type.Valid():
		add(FieldWindowType, CodeInvalidValue, "timeWindow.type must be rolling or calendarAligned")
	default:
		windowTypeOK = true
	}
	switch {
	case s.TimeWindow.Duration == "":
		add(FieldWindowDuration, CodeRequired, "timeWindow.duration is required")
	case windowTypeOK:
		if _, err := ParseWindow(s.TimeWindow.Type, s.TimeWindow.Duration); err != nil {
			add(FieldWindowDuration, CodeInvalidValue, err.Error())
		}
	}

	switch {
	case s.BudgetingMethod == "":
		add(FieldBudgetingMethod, CodeRequired, "budgetingMethod is required")
	case !s.BudgetingMethod.Valid():
		add(FieldBudgetingMethod, CodeInvalidValue, "budgetingMethod must be occurrences or timeslices")
	case s.BudgetingMethod == BudgetingOccurrences && s.Objective.Timeslice != nil:
		add(FieldTimeslice, CodeNotAllowed, "objective.timeslice is only allowed with timeslices budgeting")
	}

	return append(errs, notSupportedYet(s)...)
}

// notSupportedYet rejects the budgeting variants that are not implemented
// yet. Phase 6 (timeslices and calendar-aligned windows) deletes this
// function and adds the timeslice rules to Validate.
func notSupportedYet(s SLO) []FieldError {
	var errs []FieldError
	if s.BudgetingMethod == BudgetingTimeslices {
		errs = append(errs, FieldError{Field: FieldBudgetingMethod, Code: CodeNotSupportedYet,
			Message: "timeslices budgeting is not supported yet"})
	}
	if s.TimeWindow.Type == TimeWindowCalendarAligned {
		errs = append(errs, FieldError{Field: FieldWindowType, Code: CodeNotSupportedYet,
			Message: "calendar-aligned windows are not supported yet"})
	}
	return errs
}

// ValidateIndicator checks indicator fields for presence and length. The
// input should be normalized (Indicator.Normalize) first.
func ValidateIndicator(ind Indicator) []FieldError {
	var errs []FieldError
	required := func(field, value string, maxLen int) {
		switch {
		case value == "":
			errs = append(errs, FieldError{Field: field, Code: CodeRequired, Message: field + " is required"})
		case utf8.RuneCountInString(value) > maxLen:
			errs = append(errs, FieldError{Field: field, Code: CodeTooLong,
				Message: fmt.Sprintf("%s must be at most %d characters", field, maxLen)})
		}
	}
	required(FieldSourceTable, ind.Source.Table, MaxIdentifierLength)
	required(FieldTimestampField, ind.Source.TimestampField, MaxIdentifierLength)
	if utf8.RuneCountInString(ind.Filter) > MaxFragmentLength {
		errs = append(errs, FieldError{Field: FieldFilter, Code: CodeTooLong,
			Message: fmt.Sprintf("%s must be at most %d characters", FieldFilter, MaxFragmentLength)})
	}
	required(FieldGood, ind.Good, MaxFragmentLength)
	required(FieldTotal, ind.Total, MaxFragmentLength)
	return errs
}

// hasFieldError reports whether errs holds an error for field or one of its
// children (e.g. "indicator.source" matches "indicator.source.table").
func hasFieldError(errs []FieldError, field string) bool {
	for _, e := range errs {
		if e.Field == field || strings.HasPrefix(e.Field, field+".") {
			return true
		}
	}
	return false
}
