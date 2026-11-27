package auth

import (
	"context"

	"github.com/Aimang2002/operations/internal/core"
)

// Registry is the AuthProvider registry.
type Registry = core.Registry[core.AuthProvider]

// NewRegistry returns a registry with the local password and token
// providers backed by svc.
func NewRegistry(svc *Service) *Registry {
	r := core.NewRegistry[core.AuthProvider]("auth provider")
	_ = r.Register(LocalKind, LocalAccounts{svc: svc})
	_ = r.Register(TokenKind, Tokens{svc: svc})
	return r
}

// Provider kinds.
const (
	LocalKind = "local"
	TokenKind = "token"
)

// LocalAccounts authenticates username and password (credential kind
// "password"), with the per-source lockout.
type LocalAccounts struct{ svc *Service }

// Kind implements core.AuthProvider.
func (LocalAccounts) Kind() string { return LocalKind }

// Authenticate implements core.AuthProvider.
func (l LocalAccounts) Authenticate(ctx context.Context, c core.Credentials) (core.Principal, error) {
	if c.Kind != "password" {
		return core.Principal{}, core.NewError(core.CodeUnauthenticated, "unsupported credentials")
	}
	u, _, err := l.svc.CheckPassword(ctx, c.Username, c.Password, c.Source)
	if err != nil {
		return core.Principal{}, err
	}
	return UserPrincipal(u), nil
}

// Tokens authenticates bearer tokens (credential kind "token").
type Tokens struct{ svc *Service }

// Kind implements core.AuthProvider.
func (Tokens) Kind() string { return TokenKind }

// Authenticate implements core.AuthProvider.
func (t Tokens) Authenticate(ctx context.Context, c core.Credentials) (core.Principal, error) {
	if c.Kind != "token" {
		return core.Principal{}, core.NewError(core.CodeUnauthenticated, "unsupported credentials")
	}
	return t.svc.AuthenticateToken(ctx, c.Token, c.Source)
}
