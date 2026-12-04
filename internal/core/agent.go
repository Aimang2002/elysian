package core

import (
	"context"
	"slices"
	"time"
)

// Agent credential lifetimes (SPEC-0007 3.3, ADR-0016).
const (
	DefaultAgentCredentialTTL = 90 * 24 * time.Hour
	MaxAgentCredentialTTL     = 365 * 24 * time.Hour
	DefaultAgentSessionTTL    = time.Hour
	MaxAgentSessionTTL        = 8 * time.Hour
)

// Credential kinds of a principal (Principal.Credential).
const (
	// CredentialAgent is an agent's long-lived ops_agt_ credential: it may
	// only exchange itself for a session (POST /agents/session).
	CredentialAgent = "agent_credential"
	// CredentialSession is an ops_ses_ session of an agent.
	CredentialSession = "agent_session"
)

// Agent is a named AI agent principal with its own statements (SPEC-0007
// 3.3). Only users create, change or delete agents (agents:manage is in
// the forbidden zone).
type Agent struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	Template    string      `json:"template"`
	Statements  []Statement `json:"statements"`
	CreatedBy   string      `json:"created_by,omitempty"`
	CreatedAt   time.Time   `json:"created_at"`
	UpdatedAt   time.Time   `json:"updated_at,omitzero"`
	DeletedAt   time.Time   `json:"-"`
	// Credential is the agent's current long-lived credential (without
	// its secret), absent after a revocation.
	Credential *AgentCredential `json:"credential,omitempty"`
	// LastSessionAt is when a session was last issued for it.
	LastSessionAt time.Time `json:"last_session_at,omitzero"`
}

// AgentCredential is a long-lived ops_agt_ credential.
type AgentCredential struct {
	ID         string    `json:"id"`
	AgentID    string    `json:"agent_id"`
	SecretHash string    `json:"-"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	RevokedAt  time.Time `json:"revoked_at,omitzero"`
	LastUsedAt time.Time `json:"last_used_at,omitzero"`
	LastUsedIP string    `json:"last_used_ip,omitempty"`
}

// AgentSession is an ops_ses_ session credential. A session from a
// long-lived credential names it (CredentialID); a delegated session (a
// user handing work to the agent over the local socket) names the user
// (DelegatorID) instead. Statements, when set, narrow the session further.
type AgentSession struct {
	ID           string      `json:"id"`
	AgentID      string      `json:"agent_id"`
	CredentialID string      `json:"credential_id,omitempty"`
	DelegatorID  string      `json:"delegator_id,omitempty"`
	SecretHash   string      `json:"-"`
	Statements   []Statement `json:"statements,omitempty"`
	CreatedAt    time.Time   `json:"created_at"`
	ExpiresAt    time.Time   `json:"expires_at"`
	RevokedAt    time.Time   `json:"revoked_at,omitzero"`
	LastUsedAt   time.Time   `json:"last_used_at,omitzero"`
}

// AgentStore persists agents, their credentials and sessions.
//
// Contract: DeleteAgent and RevokeAgentCredentials revoke, in the same
// transaction, every session issued from the revoked credentials (and for
// DeleteAgent every session of the agent), so no request can use them
// afterwards.
type AgentStore interface {
	CreateAgent(ctx context.Context, a Agent) error
	UpdateAgent(ctx context.Context, a Agent) error
	GetAgent(ctx context.Context, id string) (*Agent, error)
	GetAgentByName(ctx context.Context, name string) (*Agent, error)
	ListAgents(ctx context.Context) ([]Agent, error)
	DeleteAgent(ctx context.Context, id string, at time.Time) error
	CreateAgentCredential(ctx context.Context, c AgentCredential) error
	GetAgentCredentialByHash(ctx context.Context, hash string) (*AgentCredential, error)
	RevokeAgentCredentials(ctx context.Context, agentID string, at time.Time) error
	TouchAgentCredential(ctx context.Context, id string, at time.Time, ip string) error
	CreateAgentSession(ctx context.Context, s AgentSession) error
	GetAgentSessionByHash(ctx context.Context, hash string) (*AgentSession, error)
	// GetAgentSession returns a session by id, revoked or expired ones
	// included (CodeNotFound when there is none).
	GetAgentSession(ctx context.Context, id string) (*AgentSession, error)
	TouchAgentSession(ctx context.Context, id string, at time.Time) error
}

// Agent templates (SPEC-0007 3.3): the starting points of an agent.
const (
	TemplateAIOps      = "ai_ops"
	TemplateAIObserver = "ai_observer"
)

// AgentTemplateNames lists the agent templates in display order.
var AgentTemplateNames = []string{TemplateAIOps, TemplateAIObserver}

// AgentTemplateStatements returns an agent template's statements (nil for
// an unknown name). "AI 运维" is the owner's default tier: reads, restarts
// and acks with a budget, stops and definition changes only with a
// user's approval after a plan, never closing the access path; "AI 观察员"
// only reads. groups:write and alerts:rules are not jobs and cannot wait
// for approval, so AI 运维 does not hold them (architect, 2026-12-01).
func AgentTemplateStatements(name string) []Statement {
	read := Statement{Permissions: []Permission{PermUnitsRead, PermLogsRead, PermJobsRead, PermBootsRead, PermAlertsRead, PermAuditRead, PermHostRead},
		Resources: Resources{All: true}, Effect: EffectAllow}
	switch name {
	case TemplateAIObserver:
		return []Statement{read}
	case TemplateAIOps:
		return []Statement{
			read,
			{Permissions: []Permission{PermUnitsControl, PermAlertsAck, PermAutomationPause}, Resources: Resources{All: true}, Effect: EffectAllow,
				Conditions: &Conditions{MaxPerHour: 10, CooldownPerUnit: Duration(10 * time.Minute)}},
			{Permissions: []Permission{PermUnitsStop, PermUnitsEdit, PermUnitsDelete, PermInboxManage}, Resources: Resources{All: true},
				Effect: EffectRequireApproval, Conditions: &Conditions{RequirePlan: true}},
			{Permissions: []Permission{PermAccessPathClose}, Resources: Resources{All: true}, Effect: EffectDeny},
		}
	}
	return nil
}

// BoundsAllow reports whether every bound of p (a delegating user's
// statements, a session's narrowing) allows perm on the targets: no deny
// in the bound covers them and an allow or require_approval statement
// holding the permission covers each (any statement without targets). It
// returns the refusal otherwise. A principal without bounds passes.
func (p Principal) BoundsAllow(perm Permission, targets []UnitID) (bool, string) {
	for _, b := range p.Bounds {
		for _, s := range b.Statements {
			if s.Effect != EffectDeny || !slices.Contains(s.Permissions, perm) {
				continue
			}
			if len(targets) == 0 && s.Resources.All {
				return false, b.Label + " denies " + string(perm)
			}
			for _, t := range targets {
				if s.Resources.Covers(t) {
					return false, b.Label + " denies " + string(perm) + " on " + t.String()
				}
			}
		}
		holds := false
		for _, s := range b.Statements {
			if s.Effect != EffectDeny && slices.Contains(s.Permissions, perm) {
				holds = true
			}
		}
		if !holds {
			return false, b.Label + " does not hold " + string(perm)
		}
		for _, t := range targets {
			ok := false
			for _, s := range b.Statements {
				if s.Effect != EffectDeny && slices.Contains(s.Permissions, perm) && s.Resources.Covers(t) {
					ok = true
					break
				}
			}
			if !ok {
				return false, b.Label + " does not cover " + string(perm) + " on " + t.String()
			}
		}
	}
	return true, ""
}

// Bound is one side of an intersection a principal is limited by: the
// delegating user's statements, or a session's narrowing (SPEC-0007 3.3).
type Bound struct {
	// Label names it in refusals ("user:u_1", "session").
	Label      string      `json:"label"`
	Statements []Statement `json:"statements"`
}
