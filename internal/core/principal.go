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
