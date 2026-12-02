package core

import (
	"context"
	"fmt"
)

// Risk is the risk level of an action (ai-access.md section 4).
type Risk int

// Risk levels. RiskForbidden marks actions no agent may perform.
const (
	RiskR0 Risk = iota
	RiskR1
	RiskR2
	RiskR3
	RiskForbidden
)

// String returns "R0".."R3" or "forbidden".
func (r Risk) String() string {
	switch r {
	case RiskR0:
		return "R0"
	case RiskR1:
		return "R1"
	case RiskR2:
		return "R2"
	case RiskR3:
		return "R3"
	default:
		return "forbidden"
	}
}

// MarshalText implements encoding.TextMarshaler.
func (r Risk) MarshalText() ([]byte, error) { return []byte(r.String()), nil }

// UnmarshalText implements encoding.TextUnmarshaler.
func (r *Risk) UnmarshalText(b []byte) error {
	for _, x := range []Risk{RiskR0, RiskR1, RiskR2, RiskR3, RiskForbidden} {
		if x.String() == string(b) {
			*r = x
			return nil
		}
	}
	return fmt.Errorf("unknown risk level %q", string(b))
}

// ActionRisk returns the base risk of an action on non-protected units with
// a single target. Batches of more than one unit are at least R2; any action
// on a protected unit is R3 for agents (applied by the policy).
func ActionRisk(a Action, targets int) Risk {
	var r Risk
	switch a {
	case ActionStart, ActionRestart, ActionBootStart:
		r = RiskR1
	case ActionStop, ActionEnable, ActionDisable, ActionBootPush, ActionBootPull:
		r = RiskR2
	case ActionApply, ActionDelete:
		r = RiskR3
	default:
		r = RiskR3
	}
	if targets > 1 && r < RiskR2 {
		r = RiskR2
	}
	return r
}

// Effect is a policy outcome.
type Effect string

// Policy effects.
const (
	EffectAllow           Effect = "allow"
	EffectDeny            Effect = "deny"
	EffectRequireApproval Effect = "require_approval"
)

// Refusal is a policy refusal with a stable reason code (for example
// access_path_locked) so that clients can localise it.
type Refusal struct {
	Code    string
	Message string
}

// Decision is the result of a policy evaluation.
type Decision struct {
	Effect Effect `json:"effect"`
	Reason string `json:"reason,omitempty"`
	// ReasonCode is a stable reason for a refusal (for example
	// access_path_locked), when the policy has one.
	ReasonCode string `json:"reason_code,omitempty"`
	// Policy names the policy that decided.
	Policy string `json:"policy"`
	Risk   Risk   `json:"risk"`
	// Statements are the indexes (into the principal's effective
	// statements) of the statements that decided: the matched allow or
	// require_approval statements, or the deny statement.
	Statements []int `json:"statements,omitempty"`
	// Usage is what an executed change charges to budgets and cooldowns
	// (the job engine or the API records it once the change runs).
	Usage []StatementUse `json:"-"`
}

// StatementUse is one statement's share of a change: the statement and the
// units it covered.
type StatementUse struct {
	// Index is the statement's index; Key identifies it across restarts
	// (index and content), so a changed statement starts a fresh budget.
	Index int
	Key   string
	Units []UnitID
}

// PlanStatus is what the job engine found about a request's plan_id
// (require_plan, SPEC-0007 3.1).
type PlanStatus string

// Plan statuses.
const (
	PlanNone    PlanStatus = ""        // no plan_id
	PlanValid   PlanStatus = "valid"   // a live plan of this principal with the same content
	PlanExpired PlanStatus = "expired" // unknown, expired or of another principal
	PlanStale   PlanStatus = "stale"   // the content changed since the dry run
)

// PolicyTarget is what a policy may know about a target unit.
type PolicyTarget struct {
	ID        UnitID `json:"id"`
	Protected bool   `json:"protected"`
	// AccessPath marks the unit as the deployment's access path (ADR-0013).
	AccessPath bool     `json:"access_path,omitempty"`
	Group      string   `json:"group,omitempty"`
	Tags       []string `json:"tags,omitempty"`
}

// PolicyRequest is the input of a policy decision: who wants to do what to
// which targets, and why.
type PolicyRequest struct {
	Principal Principal `json:"principal"`
	Action    Action    `json:"action"`
	// Permission is what the request needs (x-ops-permission of the
	// operation, ActionPermission of a job). PermNone: any principal.
	Permission Permission     `json:"permission"`
	Risk       Risk           `json:"risk"`
	Targets    []PolicyTarget `json:"targets"`
	Reason     string         `json:"reason,omitempty"`
	DryRun     bool           `json:"dry_run,omitempty"`
	// ClosesAccessPath is set by the caller when the request would close an
	// access path unit (stop, disable, delete, or an apply dropping
	// access_path). Restarting is never a close.
	ClosesAccessPath bool `json:"closes_access_path,omitempty"`
	// Source is the client address, "local" for the local socket (the
	// source_ips condition).
	Source string `json:"source,omitempty"`
	// Plan is what the job engine found about the request's plan_id.
	Plan PlanStatus `json:"plan,omitempty"`
	// Gate marks the route-level check of an operation that submits a
	// job: the job engine decides that change again with the expanded
	// targets, so the gate only checks the forbidden zone, deny, coverage
	// and the access path level; conditions, the switch and approval are
	// the job's.
	Gate bool `json:"gate,omitempty"`
}

// Policy decides whether a change may run. It is consulted before every job
// is created (including dry runs, so the plan can report approval needs).
//
// Contract for implementers: Decide must be side-effect free and fast (it
// may read budgets and the automation switch, never change them); it must
// deny when it cannot decide (fail closed); it must never let a non-user
// principal perform forbidden-zone actions or raise its own permissions.
type Policy interface {
	Name() string
	Decide(ctx context.Context, req PolicyRequest) (Decision, error)
}

// UsageRecorder is implemented by policies with budgets and cooldowns:
// the job engine and the API call it once a change allowed (or sent for
// approval) by d really runs. Implementations must be safe for concurrent
// use.
type UsageRecorder interface {
	RecordUsage(ctx context.Context, p Principal, d Decision) error
}

// Rechecker is implemented by policies that can re-check, when a user
// approves a ticket, the steps that may have changed since it was created
// (the automation switch and the access path level), without charging or
// re-checking budgets (SPEC-0007 3.2 step 5).
type Rechecker interface {
	Recheck(ctx context.Context, req PolicyRequest) *Refusal
}
