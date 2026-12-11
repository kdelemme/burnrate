package slo

import (
	"math"
	"testing"
)

func TestComputeStatus(t *testing.T) {
	tests := []struct {
		name   string
		total  uint64
		budget float64
		want   SummaryStatus
	}{
		{"no events", 0, 0, StatusNoData},
		{"no events ignores budget", 0, 1, StatusNoData},
		{"no events ignores negative budget", 0, -5, StatusNoData},
		{"budget exhausted exactly", 10, 0, StatusViolated},
		{"budget overspent", 10, -0.5, StatusViolated},
		{"budget barely positive", 10, 1e-9, StatusDegrading},
		{"just below threshold", 10, math.Nextafter(DegradingBudgetThreshold, 0), StatusDegrading},
		{"at threshold", 10, DegradingBudgetThreshold, StatusHealthy},
		{"above threshold", 10, 0.5, StatusHealthy},
		{"untouched", 1, 1, StatusHealthy},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ComputeStatus(tt.total, tt.budget); got != tt.want {
				t.Errorf("ComputeStatus(%d, %v) = %s, want %s", tt.total, tt.budget, got, tt.want)
			}
		})
	}
}
