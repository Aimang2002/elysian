package core

import (
	"context"
	"slices"
)

// PrincipalKind is the type of actor behind a request.
type PrincipalKind string

// Principal kinds. user, token and agent come from requests (ai-access.md
// section 3); system is the manager itself (reconciler, boot, health).
const (
	PrincipalUser   PrincipalKind = "user"
	PrincipalToken  PrincipalKind = "token"
	PrincipalAgent  PrincipalKind = "agent"
	PrincipalSystem PrincipalKind = "system"
)

// Role is a user role.
type Role string

// Roles.
const (
	RoleAdmin    Role = "admin"
	RoleOperator Role = "operator"
	RoleViewer   Role = "viewer"
)

// Scope is an API token scope.
type Scope string

// Token scopes.
const (
	ScopeRead    Scope = "read"
	ScopeOperate Scope = "operate"
	ScopeAdmin   Scope = "admin"
)

// Principal is the actor a request or job belongs to. It is carried in the
// request context, never in global state.
type Principal struct {
	Kind PrincipalKind `json:"kind"`
	ID   string        `json:"id"`
	Name string        `json:"name,omitempty"`
	// Role applies to user principals.
	Role Role `json:"role,omitempty"`
	// Scopes apply to token and agent principals.
	Scopes []Scope `json:"scopes,omitempty"`
	// TokenID identifies the credential used, when any.
	TokenID string `json:"token_id,omitempty"`
	// Tier is the agent permission tier (ai-access.md section 5), M5.
	Tier string `json:"tier,omitempty"`
	// Statements are what a token or agent may do (ADR-0014); users get
	// theirs from their role (RoleStatements).
	Statements []Statement `json:"statements,omitempty"`
	// Template names the token's template (read, operate, admin, custom).
	Template string `json:"template,omitempty"`
	// Channel is "local" for requests over the local unix socket
	// (SPEC-0005 3.3); never set for TCP requests.
	Channel string `json:"channel,omitempty"`
	// Credential says which kind of credential authenticated an agent:
	// CredentialAgent (long-lived, may only open sessions) or
	// CredentialSession (SPEC-0007 3.3).
	Credential string `json:"credential,omitempty"`
	// Chain is the principal chain as "kind:id": a delegated session is
	// user → agent → session, a credential's session agent → session.
	Chain []string `json:"chain,omitempty"`
	// Bounds limit what the principal's own statements allow: its
	// effective permissions are the intersection (delegation, narrowed
	// sessions). The principal's kind decides the forbidden zone: an
	// agent acting for a user is still an agent.
	Bounds []Bound `json:"bounds,omitempty"`
}

// ChainList is the principal chain for display and audit filtering:
// the chain, or the principal itself.
func (p Principal) ChainList() []string {
	if len(p.Chain) > 0 {
		return p.Chain
	}
	return []string{p.String()}
}

// ChannelLocal marks requests that came in over $ELYSIAN_HOME/run/elysian.sock
// from a process of the manager's own user.
const ChannelLocal = "local"

// EffectiveStatements are the statements the policy applies to p: a
// user's role, a token's or agent's own statements. System principals
// have none (the policy allows them outside the forbidden zone).
func (p Principal) EffectiveStatements() []Statement {
	if p.Kind == PrincipalUser {
		return RoleStatements(p.Role)
	}
	if len(p.Statements) == 0 && len(p.Scopes) > 0 {
		// A principal built from pre-M3 scopes only: their template.
		return TemplateStatements(ScopeTemplate(p.Scopes))
	}
	return p.Statements
}

// String returns "kind:id".
func (p Principal) String() string { return string(p.Kind) + ":" + p.ID }

// IsZero reports whether no principal is set.
func (p Principal) IsZero() bool { return p.Kind == "" }

// HasScope reports whether the principal holds scope s.
func (p Principal) HasScope(s Scope) bool { return slices.Contains(p.Scopes, s) }

// SystemPrincipal returns the principal used by the manager's own
// components; component names the initiator ("reconciler", "health").
func SystemPrincipal(component string) Principal {
	return Principal{Kind: PrincipalSystem, ID: component, Name: component}
}

type principalKey struct{}

// WithPrincipal returns a context carrying p.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom returns the principal in ctx.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok && !p.IsZero()
}
