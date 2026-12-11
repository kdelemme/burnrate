package slo

import (
	"math"
	"strings"
	"testing"
)

// validSLO is the design doc's "API availability" example.
func validSLO() SLO {
	return SLO{
		Name: "API availability",
		Indicator: Indicator{
			Source: Source{Table: "logs.http_requests", TimestampField: "timestamp"},
			Filter: "service = 'api'",
			Good:   "status < 500",
			Total:  "1",
		},
		Objective:       Objective{Target: 0.999},
		TimeWindow:      TimeWindow{Type: TimeWindowRolling, Duration: "30d"},
		BudgetingMethod: BudgetingOccurrences,
	}
}

func TestValidateAcceptsDocExample(t *testing.T) {
	if errs := Validate(validSLO()); len(errs) != 0 {
		t.Fatalf("Validate(doc example) = %+v, want no errors", errs)
	}
	s := validSLO()
	s.Indicator.Filter = "" // filter is optional
	if errs := Validate(s); len(errs) != 0 {
		t.Fatalf("Validate(no filter) = %+v, want no errors", errs)
	}
}

func TestValidateRules(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*SLO)
		field  string
		code   string
	}{
		{"name required", func(s *SLO) { s.Name = "" }, FieldName, CodeRequired},
		{"name too long", func(s *SLO) { s.Name = strings.Repeat("n", MaxNameLength+1) }, FieldName, CodeTooLong},
		{"description too long", func(s *SLO) { s.Description = strings.Repeat("d", MaxDescriptionLength+1) }, FieldDescription, CodeTooLong},
		{"table required", func(s *SLO) { s.Indicator.Source.Table = "" }, FieldSourceTable, CodeRequired},
		{"timestamp field required", func(s *SLO) { s.Indicator.Source.TimestampField = "" }, FieldTimestampField, CodeRequired},
		{"filter too long", func(s *SLO) { s.Indicator.Filter = strings.Repeat("1", MaxFragmentLength+1) }, FieldFilter, CodeTooLong},
		{"good required", func(s *SLO) { s.Indicator.Good = "" }, FieldGood, CodeRequired},
		{"good too long", func(s *SLO) { s.Indicator.Good = strings.Repeat("1", MaxFragmentLength+1) }, FieldGood, CodeTooLong},
		{"total required", func(s *SLO) { s.Indicator.Total = "" }, FieldTotal, CodeRequired},
		{"target zero", func(s *SLO) { s.Objective.Target = 0 }, FieldObjectiveTarget, CodeOutOfRange},
		{"target one", func(s *SLO) { s.Objective.Target = 1 }, FieldObjectiveTarget, CodeOutOfRange},
		{"target negative", func(s *SLO) { s.Objective.Target = -0.5 }, FieldObjectiveTarget, CodeOutOfRange},
		{"target above one", func(s *SLO) { s.Objective.Target = 99.9 }, FieldObjectiveTarget, CodeOutOfRange},
		{"target NaN", func(s *SLO) { s.Objective.Target = math.NaN() }, FieldObjectiveTarget, CodeOutOfRange},
		{"window type required", func(s *SLO) { s.TimeWindow.Type = "" }, FieldWindowType, CodeRequired},
		{"window type invalid", func(s *SLO) { s.TimeWindow.Type = "sliding" }, FieldWindowType, CodeInvalidValue},
		{"window duration required", func(s *SLO) { s.TimeWindow.Duration = "" }, FieldWindowDuration, CodeRequired},
		{"window duration invalid", func(s *SLO) { s.TimeWindow.Duration = "1M" }, FieldWindowDuration, CodeInvalidValue},
		{"window duration too long", func(s *SLO) { s.TimeWindow.Duration = "120d" }, FieldWindowDuration, CodeInvalidValue},
		{"budgeting required", func(s *SLO) { s.BudgetingMethod = "" }, FieldBudgetingMethod, CodeRequired},
		{"budgeting invalid", func(s *SLO) { s.BudgetingMethod = "events" }, FieldBudgetingMethod, CodeInvalidValue},
		{"timeslice with occurrences", func(s *SLO) { s.Objective.Timeslice = &Timeslice{Target: 0.95, Window: "1m"} }, FieldTimeslice, CodeNotAllowed},
		{"timeslices not supported yet", func(s *SLO) {
			s.BudgetingMethod = BudgetingTimeslices
			s.Objective.Timeslice = &Timeslice{Target: 0.95, Window: "1m"}
		}, FieldBudgetingMethod, CodeNotSupportedYet},
		{"calendar not supported yet", func(s *SLO) {
			s.TimeWindow = TimeWindow{Type: TimeWindowCalendarAligned, Duration: "1M"}
		}, FieldWindowType, CodeNotSupportedYet},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := validSLO()
			tt.mutate(&s)
			errs := Validate(s)
			if len(errs) != 1 {
				t.Fatalf("Validate = %+v, want exactly one error", errs)
			}
			if errs[0].Field != tt.field || errs[0].Code != tt.code || errs[0].Message == "" {
				t.Errorf("error = %+v, want field %q code %q with a message", errs[0], tt.field, tt.code)
			}
		})
	}
}

func TestValidateCollectsAllErrors(t *testing.T) {
	errs := Validate(SLO{})
	want := []string{FieldName, FieldSourceTable, FieldTimestampField, FieldGood, FieldTotal,
		FieldObjectiveTarget, FieldWindowType, FieldWindowDuration, FieldBudgetingMethod}
	if len(errs) != len(want) {
		t.Fatalf("Validate(empty) = %+v, want %d errors", errs, len(want))
	}
	for i, f := range want {
		if errs[i].Field != f {
			t.Errorf("errs[%d].Field = %q, want %q", i, errs[i].Field, f)
		}
	}
}

func TestNormalizeTrims(t *testing.T) {
	s := validSLO()
	s.Name = "  API  "
	s.Indicator.Good = "\n status < 500 \t"
	s.Indicator.Source.Table = " logs.http_requests "
	s.TimeWindow.Duration = " 30d"
	s.Status = &Status{Rollup: &RollupStatus{Revision: 9, BackfillComplete: true}}
	n := s.Normalize()
	if n.Name != "API" || n.Indicator.Good != "status < 500" || n.Indicator.Source.Table != "logs.http_requests" ||
		n.TimeWindow.Duration != "30d" || n.Status != nil {
		t.Errorf("Normalize = %+v", n)
	}
	if !n.Indicator.Equal(validSLO().Indicator) {
		t.Error("normalized indicator should equal the original")
	}
}

func TestIndicatorEqual(t *testing.T) {
	a := validSLO().Indicator
	for name, mutate := range map[string]func(*Indicator){
		"table":     func(i *Indicator) { i.Source.Table = "logs.other" },
		"timestamp": func(i *Indicator) { i.Source.TimestampField = "ts" },
		"filter":    func(i *Indicator) { i.Filter = "" },
		"good":      func(i *Indicator) { i.Good = "status < 400" },
		"total":     func(i *Indicator) { i.Total = "method = 'GET'" },
	} {
		b := a
		mutate(&b)
		if a.Equal(b) {
			t.Errorf("%s change: Equal = true, want false", name)
		}
	}
	if !a.Equal(validSLO().Indicator) {
		t.Error("identical indicators: Equal = false")
	}
}
