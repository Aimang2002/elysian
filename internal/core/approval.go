package core

import (
	"context"
	"time"
)

// ApprovalState is the lifecycle state of an approval ticket.
type ApprovalState string

// Approval states. pending is the only non-terminal one.
const (
	ApprovalPending  ApprovalState = "pending"
	ApprovalApproved ApprovalState = "approved"
	ApprovalRejected ApprovalState = "rejected"
	ApprovalExpired  ApprovalState = "expired"
	// ApprovalInvalidated: a user approved it but the re-check failed
	// (the plan changed: plan_stale; or the access path level refused it);
	// nothing ran and the requester has to ask again.
	ApprovalInvalidated ApprovalState = "invalidated"
)

// Approval durations (SPEC-0007 3.2 and open question 1).
const (
	DefaultApprovalExpiry = 30 * time.Minute
	MinApprovalExpiry     = 5 * time.Minute
	MaxApprovalExpiry     = 24 * time.Hour
	// DefaultNightApprovalExpiry is the expiry of tickets created during
	// the notification quiet hours: their reminder waits for the morning
	// summary, so they live 8 hours, and at least until the summary plus
	// the ordinary expiry.
	DefaultNightApprovalExpiry = 8 * time.Hour
)

// Approval is an approval ticket: a change a statement with the effect
// require_approval let a principal ask for, waiting for a user's decision
// (SPEC-0007 3.2). Its job stays pending_approval until then.
type Approval struct {
	ID    string        `json:"id"`
	JobID string        `json:"job_id"`
	State ApprovalState `json:"state"`
	// Principal asked for the change; Chain is the principal chain as
	// "kind:id" strings, the requester last.
	Principal Principal   `json:"principal"`
	Chain     []string    `json:"chain"`
	Reason    string      `json:"reason,omitempty"`
	Action    Action      `json:"action"`
	Targets   []UnitID    `json:"targets"`
	Objects   []ObjectRef `json:"objects,omitempty"`
	// Plan is the dry-run plan of the change and PlanHash its content
	// hash; approving re-computes it and refuses a changed plan.
	Plan     *Plan  `json:"plan,omitempty"`
	PlanHash string `json:"plan_hash"`
	// Statements are the matched require_approval statements (index and
	// content).
	Statements []MatchedStatement `json:"statements"`
	Risk       Risk               `json:"risk"`
	// Request is the change to run once approved; SkipSatisfied is its
	// planning flag (not part of JobRequest's JSON), so the plan made
	// again on approval is the same plan.
	Request       JobRequest `json:"request"`
	SkipSatisfied bool       `json:"skip_satisfied,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	ExpiresAt     time.Time  `json:"expires_at"`
	// Night is set when the ticket was created in the quiet hours: its
	// notification waits for the morning summary.
	Night     bool      `json:"night,omitempty"`
	DecidedAt time.Time `json:"decided_at,omitzero"`
	// DecidedBy is the user who approved or rejected it.
	DecidedBy *Principal `json:"decided_by,omitempty"`
	// Comment is the reason given with a decision (required to reject).
	Comment string `json:"comment,omitempty"`
	// ResultCode says why an invalidated ticket did not run (plan_stale,
	// access_path_locked, ...) or approval_expired.
	ResultCode string `json:"result_code,omitempty"`
}

// PrincipalResolver finds a principal as it is now: approving a ticket
// judges the change with the requester's current identity and
// permissions, not with the snapshot taken when it asked (SPEC-0014 2.2).
//
// Contract for implementers: Current returns p rebuilt from the stored
// accounts, tokens and agents (statements, bounds and chain as an
// authentication would build them now; Channel kept), or an error with
// CodeNotFound when p no longer exists, is disabled, or its credential
// was revoked or has expired. An agent session's own expiry does not
// count: sessions are short-lived and renewed, tickets outlive them. Any
// other error means the answer is unknown. System principals are returned
// as they are. It must not change anything.
type PrincipalResolver interface {
	Current(ctx context.Context, p Principal) (Principal, error)
}

// MatchedStatement is a statement as a decision used it.
type MatchedStatement struct {
	Index     int       `json:"index"`
	Statement Statement `json:"statement"`
}

// ApprovalQuery filters approval tickets (newest first).
type ApprovalQuery struct {
	States   []ApprovalState
	BeforeID string // created before this ticket (paging)
	Limit    int
}

// ApprovalStore persists approval tickets.
type ApprovalStore interface {
	SaveApproval(ctx context.Context, a Approval) error
	GetApproval(ctx context.Context, id string) (*Approval, error)
	ListApprovals(ctx context.Context, q ApprovalQuery) ([]Approval, error)
	// CountApprovals counts tickets in a state.
	CountApprovals(ctx context.Context, state ApprovalState) (int, error)
}

// UsageRecord is one change charged to a principal's statement (budgets
// and cooldowns). Unit is empty for changes that name no unit.
type UsageRecord struct {
	Principal string    `json:"principal"`
	Statement string    `json:"statement"`
	Unit      string    `json:"unit,omitempty"`
	Time      time.Time `json:"time"`
}

// UsageStore persists budget and cooldown usage.
type UsageStore interface {
	AddUsage(ctx context.Context, recs []UsageRecord) error
	// ListUsage returns the records since a time, oldest first.
	ListUsage(ctx context.Context, since time.Time) ([]UsageRecord, error)
	// PruneUsage forgets records before a time.
	PruneUsage(ctx context.Context, before time.Time) error
}

// SettingsStore keeps small persistent panel state (the automation
// switch).
type SettingsStore interface {
	GetSetting(ctx context.Context, key string) (string, bool, error)
	SetSetting(ctx context.Context, key, value string) error
}

// Automation is the global automation switch (SPEC-0007 3.1): while
// paused, every change by an agent, a token or an alert runbook
// (system:alert/*) is refused; users are not affected.
type Automation struct {
	Paused bool      `json:"paused"`
	Since  time.Time `json:"since,omitzero"`
	// By is who paused (or last resumed) it, as "kind:id", with Name.
	By     string `json:"by,omitempty"`
	ByName string `json:"by_name,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// PausedBy reports whether the switch applies to p: agents, tokens and the
// alert runbook principals (system:alert/<rule>).
func PausedBy(p Principal) bool {
	switch p.Kind {
	case PrincipalAgent, PrincipalToken:
		return true
	case PrincipalSystem:
		return len(p.ID) > len(AlertSystemPrefix) && p.ID[:len(AlertSystemPrefix)] == AlertSystemPrefix
	}
	return false
}

// AlertSystemPrefix is the id prefix of alert runbook principals
// (system:alert/<rule>, SPEC-0007 3.6).
const AlertSystemPrefix = "alert/"

type sourceKey struct{}

// WithSource returns a context carrying the request's source: the client
// address, or "local" for the local socket (the source_ips condition).
func WithSource(ctx context.Context, source string) context.Context {
	return context.WithValue(ctx, sourceKey{}, source)
}

// SourceFrom returns the request source in ctx ("" when unknown).
func SourceFrom(ctx context.Context) string {
	s, _ := ctx.Value(sourceKey{}).(string)
	return s
}
