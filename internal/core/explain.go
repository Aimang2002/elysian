package core

import (
	"context"
	"time"
)

// Explanation is a decision with its trace: what each step of the
// decision order found (ADR-0014 section 2) and each statement's state
// (POST /policy/explain, SPEC-0007 3.1). It is computed by the same code
// as Decide, so the two never disagree.
type Explanation struct {
	Decision   Decision         `json:"decision"`
	Steps      []ExplainStep    `json:"steps"`
	Statements []StatementTrace `json:"statements"`
}

// ExplainStep is one step of the decision order.
type ExplainStep struct {
	// Step is 1-7: forbidden_zone, deny, coverage, conditions,
	// access_path, effect, automation.
	Step int    `json:"step"`
	Name string `json:"name"`
	// Result is pass, deny, skip, allow or require_approval.
	Result     string `json:"result"`
	Detail     string `json:"detail,omitempty"`
	ReasonCode string `json:"reason_code,omitempty"`
}

// Step results.
const (
	StepPass = "pass"
	StepDeny = "deny"
	StepSkip = "skip"
)

// StatementTrace is one statement as a decision saw it.
type StatementTrace struct {
	Index  int    `json:"index"`
	Effect Effect `json:"effect"`
	// Holds: the statement names the permission; Covers: the targets in
	// its resource scope.
	Holds  bool     `json:"holds"`
	Covers []string `json:"covers,omitempty"`
	// Matched: it took part in the decision.
	Matched bool `json:"matched"`
	// Failed is the reason code of the condition that did not hold.
	Failed string `json:"failed,omitempty"`
	// Usage is its budget and cooldowns, when it has any.
	Usage *StatementUsage `json:"usage,omitempty"`
}

// StatementUsage is a statement's budget and cooldown state for a
// principal (GET /auth/me, POST /policy/explain).
type StatementUsage struct {
	Index int `json:"index"`
	// MaxPerHour, Used and Remaining: the budget of the sliding hour
	// (absent without max_per_hour). ResetsAt is when the oldest counted
	// change leaves the window.
	MaxPerHour int       `json:"max_per_hour,omitempty"`
	Used       int       `json:"used"`
	Remaining  *int      `json:"remaining,omitempty"`
	ResetsAt   time.Time `json:"resets_at,omitzero"`
	// Cooldown is cooldown_per_unit; Cooling lists the units still
	// cooling down and until when.
	Cooldown Duration      `json:"cooldown_per_unit,omitempty"`
	Cooling  []UnitCooling `json:"cooling,omitempty"`
}

// UnitCooling is one unit in cooldown.
type UnitCooling struct {
	Unit  string    `json:"unit"`
	Until time.Time `json:"until"`
}

// Explainer is implemented by policies that can explain a decision.
type Explainer interface {
	Explain(ctx context.Context, req PolicyRequest) (Explanation, error)
}

// UsageReporter is implemented by policies with budgets: the usage of a
// principal's statements that have max_per_hour or cooldown_per_unit.
type UsageReporter interface {
	StatementUsage(p Principal) []StatementUsage
}
