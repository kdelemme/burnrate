package slo

// SummaryStatus is the health of an SLO in a summary (doc "Views" → status).
type SummaryStatus string

// Summary statuses, from worst to best: VIOLATED, DEGRADING, HEALTHY. NO_DATA
// is reported when the window holds no events.
const (
	StatusNoData    SummaryStatus = "NO_DATA"
	StatusViolated  SummaryStatus = "VIOLATED"
	StatusDegrading SummaryStatus = "DEGRADING"
	StatusHealthy   SummaryStatus = "HEALTHY"
)

// DegradingBudgetThreshold is the remaining error budget below which an SLO
// is DEGRADING (plan Open Questions: 20% budget remaining, not burn rate > 1).
const DegradingBudgetThreshold = 0.2

// ComputeStatus derives the status from the window's total events and the
// remaining error budget (a share: 1 = untouched, ≤ 0 = exhausted).
// budgetRemaining is ignored when total is 0.
func ComputeStatus(total uint64, budgetRemaining float64) SummaryStatus {
	switch {
	case total == 0:
		return StatusNoData
	case budgetRemaining <= 0:
		return StatusViolated
	case budgetRemaining < DegradingBudgetThreshold:
		return StatusDegrading
	}
	return StatusHealthy
}
