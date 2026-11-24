package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// Store is the persistence the service needs.
type Store interface {
	core.UserStore
	core.SessionStore
	core.TokenStore
}

// Options configures the service.
type Options struct {
	Store      Store
	Clock      core.Clock
	Logger     *slog.Logger
	SessionTTL time.Duration // default 24h
	Params     Params        // default DefaultParams
	// LockoutThreshold failures within LockoutWindow lock a source for
	// LockoutDuration (defaults 5, 15m, 5m).
	LockoutThreshold int
	LockoutWindow    time.Duration
	LockoutDuration  time.Duration
}

// TokenPrefix starts every API token.
const TokenPrefix = "opst_"

// Service implements accounts, sessions and tokens.
type Service struct {
	opts      Options
	limiter   *Limiter
	dummyHash string
}

// New creates the service.
func New(opts Options) (*Service, error) {
	if opts.Clock == nil {
		opts.Clock = core.SystemClock{}
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.SessionTTL <= 0 {
		opts.SessionTTL = 24 * time.Hour
	}
	if opts.Params.Memory == 0 {
		opts.Params = DefaultParams
	}
	if opts.LockoutThreshold <= 0 {
		opts.LockoutThreshold = 5
	}
	if opts.LockoutWindow <= 0 {
		opts.LockoutWindow = 15 * time.Minute
	}
	if opts.LockoutDuration <= 0 {
		opts.LockoutDuration = 5 * time.Minute
	}
	// Verifying against a dummy hash when the user does not exist keeps
	// the response time independent of whether the username is valid.
	dummy, err := HashPassword("dummy-password-for-timing", opts.Params)
	if err != nil {
		return nil, err
	}
	return &Service{opts: opts, limiter: NewLimiter(opts.Clock, opts.LockoutThreshold, opts.LockoutWindow, opts.LockoutDuration), dummyHash: dummy}, nil
}

var usernameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// UserPrincipal maps a user to its principal.
func UserPrincipal(u *core.User) core.Principal {
	return core.Principal{Kind: core.PrincipalUser, ID: u.ID, Name: u.Username, Role: u.Role}
}

// TokenPrincipal maps a token to its principal.
func TokenPrincipal(t *core.Token) core.Principal {
	kind := core.PrincipalToken
	if t.Kind == core.TokenKindAgent {
		kind = core.PrincipalAgent
	}
	return core.Principal{Kind: kind, ID: t.ID, Name: t.Name, Scopes: t.Scopes, TokenID: t.ID, Tier: t.Tier}
}

// CreateUser creates a local account.
func (s *Service) CreateUser(ctx context.Context, username, password string, role core.Role) (*core.User, error) {
	if !usernameRe.MatchString(username) {
		return nil, core.Errorf(core.CodeInvalidArgument, "invalid username %q: use lower-case letters, digits, '.', '_' or '-'", username)
	}
	switch role {
	case core.RoleAdmin, core.RoleOperator, core.RoleViewer:
	default:
		return nil, core.Errorf(core.CodeInvalidArgument, "invalid role %q", role)
	}
	if err := CheckPasswordPolicy(password); err != nil {
		return nil, err
	}
	hash, err := HashPassword(password, s.opts.Params)
	if err != nil {
		return nil, err
	}
	now := s.opts.Clock.Now()
	u := core.User{ID: randomID("u_"), Username: username, PasswordHash: hash, Role: role, CreatedAt: now, UpdatedAt: now}
	if err := s.opts.Store.CreateUser(ctx, u); err != nil {
		return nil, err
	}
	return &u, nil
}

// SetPassword changes a user's password and ends all of its sessions.
func (s *Service) SetPassword(ctx context.Context, username, password string) error {
	if err := CheckPasswordPolicy(password); err != nil {
		return err
	}
	u, err := s.opts.Store.GetUserByName(ctx, username)
	if err != nil {
		return err
	}
	hash, err := HashPassword(password, s.opts.Params)
	if err != nil {
		return err
	}
	if err := s.opts.Store.UpdateUserPassword(ctx, u.ID, hash); err != nil {
		return err
	}
	return s.opts.Store.DeleteUserSessions(ctx, u.ID)
}

var errBadLogin = core.NewError(core.CodeUnauthenticated, "invalid username or password").
	WithHint("check the credentials; repeated failures lock this client address for 5 minutes")

// CheckPassword verifies credentials, applying the per-source lockout. It
// returns locked=true when this failure locked the source.
func (s *Service) CheckPassword(ctx context.Context, username, password, source string) (*core.User, bool, error) {
	if until, locked := s.limiter.Locked(source); locked {
		return nil, false, lockedError(until, s.opts.Clock.Now())
	}
	u, err := s.opts.Store.GetUserByName(ctx, username)
	hash := s.dummyHash
	if err == nil {
		hash = u.PasswordHash
	} else if !core.IsCode(err, core.CodeNotFound) {
		return nil, false, err
	}
	ok, verr := VerifyPassword(password, hash)
	if err != nil || verr != nil || !ok || u.Disabled {
		until, locked := s.limiter.Fail(source)
		if locked {
			return nil, true, lockedError(until, s.opts.Clock.Now())
		}
		return nil, false, errBadLogin
	}
	s.limiter.Reset(source)
	return u, false, nil
}

func lockedError(until, now time.Time) *core.Error {
	secs := int(until.Sub(now).Seconds()) + 1
	return core.Errorf(core.CodeLoginLocked, "too many failed logins from this address").
		WithHint("wait before trying again").WithDetail("retry_after_seconds", secs)
}

// ChangeOwnPassword verifies the current password of a user (counting
// failures towards the source's lockout), sets the new one and ends every
// other session of the user; keep is the session to keep (may be nil).
func (s *Service) ChangeOwnPassword(ctx context.Context, userID, current, next, source string, keep *core.Session) error {
	u, err := s.opts.Store.GetUser(ctx, userID)
	if err != nil {
		return err
	}
	if _, _, err := s.CheckPassword(ctx, u.Username, current, source); err != nil {
		if core.IsCode(err, core.CodeUnauthenticated) {
			return core.NewError(core.CodeInvalidArgument, "the current password is wrong").
				WithHint("repeated failures lock this client address for 5 minutes")
		}
		return err
	}
	if err := CheckPasswordPolicy(next); err != nil {
		return err
	}
	hash, err := HashPassword(next, s.opts.Params)
	if err != nil {
		return err
	}
	if err := s.opts.Store.UpdateUserPassword(ctx, u.ID, hash); err != nil {
		return err
	}
	if err := s.opts.Store.DeleteUserSessions(ctx, u.ID); err != nil {
		return err
	}
	if keep != nil {
		return s.opts.Store.CreateSession(ctx, *keep)
	}
	return nil
}

// LoginResult is a new session. Secret and CSRFToken are returned to the
// client once and never stored in clear.
type LoginResult struct {
	Principal core.Principal
	Secret    string
	CSRFToken string
	ExpiresAt time.Time
}

// Login checks credentials and creates a session. locked reports whether
// this attempt locked the source.
func (s *Service) Login(ctx context.Context, username, password, source string) (*LoginResult, bool, error) {
	u, locked, err := s.CheckPassword(ctx, username, password, source)
	if err != nil {
		return nil, locked, err
	}
	secret, err := randomSecret("")
	if err != nil {
		return nil, false, err
	}
	csrf := DeriveCSRF(secret)
	now := s.opts.Clock.Now()
	sess := core.Session{IDHash: HashSecret(secret), UserID: u.ID, CSRFHash: HashSecret(csrf), Source: source,
		CreatedAt: now, ExpiresAt: now.Add(s.opts.SessionTTL), LastSeenAt: now}
	_ = s.opts.Store.DeleteExpiredSessions(ctx, now)
	if err := s.opts.Store.CreateSession(ctx, sess); err != nil {
		return nil, false, err
	}
	return &LoginResult{Principal: UserPrincipal(u), Secret: secret, CSRFToken: csrf, ExpiresAt: sess.ExpiresAt}, false, nil
}

var errBadSession = core.NewError(core.CodeUnauthenticated, "session expired or invalid").WithHint("log in again")

// AuthenticateSession resolves a session cookie value.
func (s *Service) AuthenticateSession(ctx context.Context, secret string) (core.Principal, *core.Session, error) {
	if secret == "" {
		return core.Principal{}, nil, errBadSession
	}
	sess, err := s.opts.Store.GetSession(ctx, HashSecret(secret))
	if err != nil {
		if core.IsCode(err, core.CodeNotFound) {
			return core.Principal{}, nil, errBadSession
		}
		return core.Principal{}, nil, err
	}
	now := s.opts.Clock.Now()
	if !now.Before(sess.ExpiresAt) {
		_ = s.opts.Store.DeleteSession(ctx, sess.IDHash)
		return core.Principal{}, nil, errBadSession
	}
	u, err := s.opts.Store.GetUser(ctx, sess.UserID)
	if err != nil || u.Disabled {
		return core.Principal{}, nil, errBadSession
	}
	if now.Sub(sess.LastSeenAt) > time.Minute {
		_ = s.opts.Store.TouchSession(ctx, sess.IDHash, now)
	}
	return UserPrincipal(u), sess, nil
}

// DeriveCSRF returns the CSRF token of a session. It is derived from the
// session secret, so the server can hand it out again (GET /auth/me)
// without storing it; only its hash is kept with the session.
func DeriveCSRF(sessionSecret string) string {
	sum := sha256.Sum256([]byte("ops-csrf:" + sessionSecret))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// CheckCSRF compares a presented CSRF token with the session's, in
// constant time.
func CheckCSRF(sess *core.Session, token string) bool {
	if sess == nil || token == "" {
		return false
	}
	return equalHash(HashSecret(token), sess.CSRFHash)
}

// Logout deletes a session.
func (s *Service) Logout(ctx context.Context, sess *core.Session) error {
	if sess == nil {
		return nil
	}
	return s.opts.Store.DeleteSession(ctx, sess.IDHash)
}

var errBadToken = core.NewError(core.CodeUnauthenticated, "invalid, expired or revoked token").WithHint("create a new token")

// AuthenticateToken resolves a bearer token.
func (s *Service) AuthenticateToken(ctx context.Context, secret string) (core.Principal, error) {
	if !strings.HasPrefix(secret, TokenPrefix) || len(secret) > 200 {
		return core.Principal{}, errBadToken
	}
	h := HashSecret(secret)
	t, err := s.opts.Store.GetTokenByHash(ctx, h)
	if err != nil {
		if core.IsCode(err, core.CodeNotFound) {
			return core.Principal{}, errBadToken
		}
		return core.Principal{}, err
	}
	now := s.opts.Clock.Now()
	if !equalHash(h, t.SecretHash) || !t.RevokedAt.IsZero() || (!t.ExpiresAt.IsZero() && !now.Before(t.ExpiresAt)) {
		return core.Principal{}, errBadToken
	}
	if now.Sub(t.LastUsedAt) > time.Minute {
		_ = s.opts.Store.TouchToken(ctx, t.ID, now)
	}
	return TokenPrincipal(t), nil
}

// TokenRequest describes a token to create.
type TokenRequest struct {
	Name      string
	Kind      core.TokenKind
	Scopes    []core.Scope
	ExpiresIn time.Duration
	CreatedBy string
}

// CreateToken creates a token and returns it with its secret, which is
// not stored and cannot be retrieved again.
func (s *Service) CreateToken(ctx context.Context, req TokenRequest) (core.Token, string, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 100 {
		return core.Token{}, "", core.NewError(core.CodeInvalidArgument, "token name must have 1 to 100 characters")
	}
	if req.Kind == "" {
		req.Kind = core.TokenKindToken
	}
	if req.Kind != core.TokenKindToken && req.Kind != core.TokenKindAgent {
		return core.Token{}, "", core.Errorf(core.CodeInvalidArgument, "invalid token kind %q", req.Kind)
	}
	if len(req.Scopes) == 0 {
		return core.Token{}, "", core.NewError(core.CodeInvalidArgument, "at least one scope is required (read, operate, admin)")
	}
	for _, sc := range req.Scopes {
		switch sc {
		case core.ScopeRead, core.ScopeOperate, core.ScopeAdmin:
		default:
			return core.Token{}, "", core.Errorf(core.CodeInvalidArgument, "invalid scope %q", sc)
		}
	}
	if req.ExpiresIn < 0 {
		return core.Token{}, "", core.NewError(core.CodeInvalidArgument, "expiry must be positive")
	}
	secret, err := randomSecret(TokenPrefix)
	if err != nil {
		return core.Token{}, "", err
	}
	now := s.opts.Clock.Now()
	t := core.Token{ID: randomID("t_"), Name: name, Kind: req.Kind, SecretHash: HashSecret(secret), Scopes: req.Scopes,
		CreatedBy: req.CreatedBy, CreatedAt: now}
	if req.ExpiresIn > 0 {
		t.ExpiresAt = now.Add(req.ExpiresIn)
	}
	if err := s.opts.Store.CreateToken(ctx, t); err != nil {
		return core.Token{}, "", err
	}
	return t, secret, nil
}

// ListTokens lists tokens without secrets.
func (s *Service) ListTokens(ctx context.Context) ([]core.Token, error) {
	return s.opts.Store.ListTokens(ctx)
}

// RevokeToken revokes a token.
func (s *Service) RevokeToken(ctx context.Context, id string) error {
	return s.opts.Store.RevokeToken(ctx, id, s.opts.Clock.Now())
}

// HasUsers reports whether any account exists.
func (s *Service) HasUsers(ctx context.Context) (bool, error) {
	n, err := s.opts.Store.CountUsers(ctx)
	return n > 0, err
}
