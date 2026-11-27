package core

import (
	"context"
	"time"
)

// User is a local account. PasswordHash is an encoded argon2id hash and is
// never serialized.
type User struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	PasswordHash string    `json:"-"`
	Role         Role      `json:"role"`
	Disabled     bool      `json:"disabled,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Session is a browser session. Only hashes of the session secret and its
// CSRF token are stored.
type Session struct {
	IDHash     string
	UserID     string
	CSRFHash   string
	Source     string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	LastSeenAt time.Time
}

// TokenKind distinguishes plain API tokens from AI agent credentials.
type TokenKind string

// Token kinds.
const (
	TokenKindToken TokenKind = "token"
	TokenKindAgent TokenKind = "agent"
)

// Token is an API token. Only the hash of its secret is stored.
type Token struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Kind       TokenKind `json:"kind"`
	SecretHash string    `json:"-"`
	// Scopes are the pre-M3 grant (read, operate, admin), kept for the
	// record; Statements are what the token may do (ADR-0014).
	Scopes     []Scope     `json:"scopes"`
	Statements []Statement `json:"statements"`
	// Template is read, operate, admin or custom.
	Template string `json:"template,omitempty"`
	// Format is TokenFormatPAT (ops_pat_ with a checksum) or
	// TokenFormatLegacy (the pre-M3 opst_ secrets, still accepted).
	Format     string    `json:"format"`
	Tier       string    `json:"tier,omitempty"`
	CreatedBy  string    `json:"created_by,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at,omitzero"`
	LastUsedAt time.Time `json:"last_used_at,omitzero"`
	// LastUsedIP is the client address of the last use (through trusted
	// proxies: the real client).
	LastUsedIP string    `json:"last_used_ip,omitempty"`
	RevokedAt  time.Time `json:"revoked_at,omitzero"`
}

// Token secret formats.
const (
	TokenFormatPAT    = "pat"
	TokenFormatLegacy = "legacy"
)

// UserStore persists local accounts.
type UserStore interface {
	CreateUser(ctx context.Context, u User) error
	GetUser(ctx context.Context, id string) (*User, error)
	GetUserByName(ctx context.Context, username string) (*User, error)
	UpdateUserPassword(ctx context.Context, id, hash string) error
	CountUsers(ctx context.Context) (int, error)
	// FirstAdmin is the oldest enabled admin account (the local channel
	// acts as it); CodeNotFound when there is none.
	FirstAdmin(ctx context.Context) (*User, error)
}

// SessionStore persists browser sessions.
type SessionStore interface {
	CreateSession(ctx context.Context, s Session) error
	GetSession(ctx context.Context, idHash string) (*Session, error)
	TouchSession(ctx context.Context, idHash string, at time.Time) error
	DeleteSession(ctx context.Context, idHash string) error
	DeleteUserSessions(ctx context.Context, userID string) error
	DeleteExpiredSessions(ctx context.Context, now time.Time) error
}

// TokenStore persists API tokens.
type TokenStore interface {
	CreateToken(ctx context.Context, t Token) error
	GetToken(ctx context.Context, id string) (*Token, error)
	GetTokenByHash(ctx context.Context, secretHash string) (*Token, error)
	ListTokens(ctx context.Context) ([]Token, error)
	RevokeToken(ctx context.Context, id string, at time.Time) error
	TouchToken(ctx context.Context, id string, at time.Time, ip string) error
	// SetTokenGrant replaces a token's statements and template (the
	// migration of the old scopes).
	SetTokenGrant(ctx context.Context, id string, statements []Statement, template string) error
}
