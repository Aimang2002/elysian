package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// Store is the persistence the service needs.
type Store interface {
	core.UserStore
	core.SessionStore
	core.TokenStore
	core.AgentStore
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
	// Login bounds the password checks (SPEC-0013 A1); zero fields take
	// the defaults (2/s and 10 per source, 10/s in all, half the cores).
	Login LoginLimits
}

// TokenPrefix starts the pre-M3 API tokens, which stay valid until they
// expire or are revoked (shown as "旧格式").
const TokenPrefix = "opst_"

// Service implements accounts, sessions and tokens.
type Service struct {
	opts      Options
	limiter   *Limiter
	gate      *loginGate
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
	return &Service{opts: opts, limiter: NewLimiter(opts.Clock, opts.LockoutThreshold, opts.LockoutWindow, opts.LockoutDuration),
		gate: newLoginGate(opts.Clock, opts.Login), dummyHash: dummy}, nil
}

var usernameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// LogName is how the username of a login attempt is written into the
// audit and the auth.failed event (SPEC-0012 3.2): as it is when it is a
// valid username, otherwise "<invalid len=N>" with its length in bytes
// and nothing of its text, so a request cannot fill the database.
func LogName(username string) string {
	if usernameRe.MatchString(username) {
		return username
	}
	return fmt.Sprintf("<invalid len=%d>", len(username))
}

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
	stmts := t.Statements
	tmpl := t.Template
	if len(stmts) == 0 {
		// Not migrated yet: the template of its old scopes.
		tmpl = core.ScopeTemplate(t.Scopes)
		stmts = core.TemplateStatements(tmpl)
	}
	return core.Principal{Kind: kind, ID: t.ID, Name: t.Name, Scopes: t.Scopes, TokenID: t.ID, Tier: t.Tier, Statements: stmts, Template: tmpl}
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

// CheckPassword verifies credentials, applying the per-source lockout and
// the login limits (SPEC-0013 A1): a check beyond them fails with
// rate_limited at once, without hashing and without counting as a failure.
// It returns locked=true when this failure locked the source.
func (s *Service) CheckPassword(ctx context.Context, username, password, source string) (*core.User, bool, error) {
	if until, locked := s.limiter.Locked(source); locked {
		return nil, false, lockedError(until, s.opts.Clock.Now())
	}
	// An unknown username costs the same check as a known one (the dummy
	// hash), so neither the limits nor the time tell whether it exists.
	done, gerr := s.gate.enter(source)
	if gerr != nil {
		return nil, false, gerr
	}
	u, err := s.opts.Store.GetUserByName(ctx, username)
	hash := s.dummyHash
	if err == nil {
		hash = u.PasswordHash
	} else if !core.IsCode(err, core.CodeNotFound) {
		done()
		return nil, false, err
	}
	ok, verr := VerifyPassword(password, hash)
	done()
	if err != nil || verr != nil || !ok || u.Disabled {
		until, locked := s.limiter.Fail(source)
		if locked {
			return nil, true, lockedError(until, s.opts.Clock.Now())
		}
		return nil, false, errBadLogin
	}
	s.limiter.Reset(source)
	s.gate.succeeded(source)
	return u, false, nil
}

// KnownSource reports whether source logged in successfully since the
// panel started (the bounded in-memory list of SPEC-0013 A1): the API
// lets it past the global bound on requests without credentials, so the
// owner can reach the login page during a flood.
func (s *Service) KnownSource(source string) bool { return s.gate.isKnown(source) }

// TakeLoginRefusals returns how many password checks the login limits
// refused since the last call (logged as one line, not one per attempt).
func (s *Service) TakeLoginRefusals() int { return s.gate.takeRefused() }

// TableEviction is how many entries one in-memory table dropped at its
// bound (SPEC-0013 A4).
type TableEviction struct {
	Table   string
	Dropped int
	Limit   int
}

// TakeEvictions returns, for each of the login tables (per-source rate
// buckets, sources that logged in, sources with failures), how many
// entries its bound dropped since the last call; tables that dropped none
// are left out. The caller logs them as one warning per table.
func (s *Service) TakeEvictions() []TableEviction {
	var out []TableEviction
	src, known := s.gate.takeEvicted()
	for _, e := range []TableEviction{{"login_rate_sources", src, maxSourceBuckets}, {"login_known_sources", known, maxKnownSources},
		{"login_failures", s.limiter.takeEvicted(), maxLimitEntries}} {
		if e.Dropped > 0 {
			out = append(out, e)
		}
	}
	return out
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
// this attempt locked the source. An attempt from a source that was locked
// already fails with login_locked and locked false: it is only counted in
// memory, and LockSummaries reports the count once the lock ends or the
// source logs in (SPEC-0012 3.2).
func (s *Service) Login(ctx context.Context, username, password, source string) (*LoginResult, bool, error) {
	u, locked, err := s.CheckPassword(ctx, username, password, source)
	if err != nil {
		if !locked && core.IsCode(err, core.CodeLoginLocked) {
			s.limiter.Suppress(source, LogName(username))
		}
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

// LockSummaries returns, once each, the attempts locked sources made that
// were only counted (SPEC-0012 3.2): for every lock that ended, or whose
// source has logged in since. The caller records one auth.failed event and
// one audit entry per summary.
func (s *Service) LockSummaries() []LockSummary { return s.limiter.TakeSummaries() }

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

// AuthenticateToken resolves a bearer token presented from client address
// ip (recorded as the token's last use). Both the ops_pat_ secrets and the
// pre-M3 opst_ ones are accepted; a new-format secret with a wrong
// checksum is refused before any lookup.
func (s *Service) AuthenticateToken(ctx context.Context, secret, ip string) (core.Principal, error) {
	if len(secret) > 200 {
		return core.Principal{}, errBadToken
	}
	switch {
	case strings.HasPrefix(secret, AgentPrefix):
		return s.authenticateAgentCredential(ctx, secret, ip)
	case strings.HasPrefix(secret, SessionPrefix):
		return s.authenticateAgentSession(ctx, secret)
	case strings.HasPrefix(secret, PATPrefix):
		if !ValidPAT(secret) {
			return core.Principal{}, errBadToken
		}
	case strings.HasPrefix(secret, TokenPrefix):
	default:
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
	if now.Sub(t.LastUsedAt) > time.Minute || t.LastUsedIP != ip {
		_ = s.opts.Store.TouchToken(ctx, t.ID, now, ip)
	}
	return TokenPrincipal(t), nil
}

// Token lifetimes (ADR-0014 section 4).
const (
	DefaultTokenTTL = 30 * 24 * time.Hour
	MaxTokenTTL     = 365 * 24 * time.Hour
)

// TokenRequest describes a token to create.
type TokenRequest struct {
	Name string
	Kind core.TokenKind
	// Template (read, operate, admin, custom) and Statements: the grant.
	// Without statements the template's are used. Scopes is the pre-M3
	// form (read, operate, admin), mapped to its template.
	Template   string
	Statements []core.Statement
	Scopes     []core.Scope
	// ExpiresIn is the lifetime (0: DefaultTokenTTL; at most MaxTokenTTL).
	ExpiresIn time.Duration
	// NeverExpires creates a token without expiry; only allowed when
	// AllowNever is set (an admin session that confirmed it, or the local
	// CLI set-up).
	NeverExpires bool
	AllowNever   bool
	// Creator is the principal creating the token: a token can never
	// create one, and a user can only grant what it holds itself. The
	// zero principal is the manager itself (elysian admin).
	Creator   core.Principal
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
	if req.Kind == core.TokenKindAgent {
		// SPEC-0007 (architect, 2026-12-01): AI access goes through agents,
		// whose credential only opens short sessions. Existing agent-kind
		// tokens keep working until they expire or are revoked.
		return core.Token{}, "", core.NewError(core.CodeInvalidArgument, "tokens of kind agent can no longer be created").
			WithHint("create an AI agent instead: POST /agents (设置 › AI 代理)")
	}
	if req.Kind != core.TokenKindToken {
		return core.Token{}, "", core.Errorf(core.CodeInvalidArgument, "invalid token kind %q", req.Kind)
	}
	if !req.Creator.IsZero() && req.Creator.Kind != core.PrincipalUser {
		return core.Token{}, "", core.NewError(core.CodeForbidden, "only a user can create tokens; tokens cannot create tokens")
	}
	stmts, template, err := grantOf(req)
	if err != nil {
		return core.Token{}, "", err
	}
	for i, st := range stmts {
		if err := st.Validate(); err != nil {
			return core.Token{}, "", core.AsError(err).WithDetail("statement", i)
		}
	}
	if !req.Creator.IsZero() {
		if err := withinCreator(req.Creator, stmts); err != nil {
			return core.Token{}, "", err
		}
	}
	now := s.opts.Clock.Now()
	var expires time.Time
	switch {
	case req.NeverExpires && !req.AllowNever:
		return core.Token{}, "", core.NewError(core.CodeForbidden, "only an admin session can create a token that never expires, after confirming it")
	case req.NeverExpires:
		if req.Kind == core.TokenKindAgent {
			return core.Token{}, "", core.NewError(core.CodeInvalidArgument, "agent credentials must expire")
		}
	case req.ExpiresIn < 0:
		return core.Token{}, "", core.NewError(core.CodeInvalidArgument, "expiry must be positive")
	case req.ExpiresIn > MaxTokenTTL:
		return core.Token{}, "", core.NewError(core.CodeInvalidArgument, "a token can live at most one year (8760h)")
	case req.ExpiresIn == 0:
		expires = now.Add(DefaultTokenTTL)
	default:
		expires = now.Add(req.ExpiresIn)
	}
	secret, err := NewPAT()
	if err != nil {
		return core.Token{}, "", err
	}
	t := core.Token{ID: randomID("t_"), Name: name, Kind: req.Kind, SecretHash: HashSecret(secret), Scopes: req.Scopes,
		Statements: stmts, Template: template, Format: core.TokenFormatPAT, CreatedBy: req.CreatedBy, CreatedAt: now, ExpiresAt: expires}
	if t.Scopes == nil {
		t.Scopes = []core.Scope{}
	}
	if err := s.opts.Store.CreateToken(ctx, t); err != nil {
		return core.Token{}, "", err
	}
	return t, secret, nil
}

// grantOf resolves a request's statements and template name.
func grantOf(req TokenRequest) ([]core.Statement, string, error) {
	switch {
	case len(req.Statements) > 0:
		tmpl := req.Template
		if tmpl == "" {
			tmpl = core.TemplateCustom
		}
		return req.Statements, tmpl, nil
	case req.Template != "" && req.Template != core.TemplateCustom:
		st := core.TemplateStatements(req.Template)
		if st == nil {
			return nil, "", core.Errorf(core.CodeInvalidArgument, "unknown template %q (read, operate, admin, custom)", req.Template)
		}
		return st, req.Template, nil
	case len(req.Scopes) > 0:
		for _, sc := range req.Scopes {
			switch sc {
			case core.ScopeRead, core.ScopeOperate, core.ScopeAdmin:
			default:
				return nil, "", core.Errorf(core.CodeInvalidArgument, "invalid scope %q", sc)
			}
		}
		tmpl := core.ScopeTemplate(req.Scopes)
		return core.TemplateStatements(tmpl), tmpl, nil
	}
	return nil, "", core.NewError(core.CodeInvalidArgument, "a token needs a template or statements")
}

// withinCreator refuses statements that grant more than the creator holds:
// every allowed permission must be one the creator holds on all resources
// its statements cover (users hold their role's).
func withinCreator(creator core.Principal, stmts []core.Statement) error {
	own := creator.EffectiveStatements()
	for _, st := range stmts {
		if st.Effect == core.EffectDeny {
			continue
		}
		for _, p := range st.Permissions {
			if g := core.CheckStatements(own, p, nil); !g.Allowed {
				return core.Errorf(core.CodeForbidden, "a token cannot get %s: its creator does not hold it", p).WithDetail("permission", string(p))
			}
		}
	}
	return nil
}

// ListTokens lists tokens without secrets.
func (s *Service) ListTokens(ctx context.Context) ([]core.Token, error) {
	return s.opts.Store.ListTokens(ctx)
}

// RevokeToken revokes a token.
func (s *Service) RevokeToken(ctx context.Context, id string) error {
	return s.opts.Store.RevokeToken(ctx, id, s.opts.Clock.Now())
}

// MigratedToken is one token MigrateTokens converted.
type MigratedToken struct {
	ID       string
	Name     string
	Scopes   []core.Scope
	Template string
}

// MigrateTokens gives every token that still only has the pre-M3 scopes
// the statements of its template (read, operate, admin; admin without the
// forbidden zone). Expiry and secrets are kept. It is idempotent and
// returns what it converted, for the audit.
func (s *Service) MigrateTokens(ctx context.Context) ([]MigratedToken, error) {
	toks, err := s.opts.Store.ListTokens(ctx)
	if err != nil {
		return nil, err
	}
	var out []MigratedToken
	for _, t := range toks {
		if len(t.Statements) > 0 {
			continue
		}
		tmpl := core.ScopeTemplate(t.Scopes)
		stmts := core.TemplateStatements(tmpl)
		if stmts == nil {
			stmts = []core.Statement{}
		}
		if err := s.opts.Store.SetTokenGrant(ctx, t.ID, stmts, tmpl); err != nil {
			return out, err
		}
		out = append(out, MigratedToken{ID: t.ID, Name: t.Name, Scopes: t.Scopes, Template: tmpl})
	}
	return out, nil
}

// LocalAdmin is the principal of the local channel: the oldest enabled
// admin account, marked with the local channel.
func (s *Service) LocalAdmin(ctx context.Context) (core.Principal, error) {
	u, err := s.opts.Store.FirstAdmin(ctx)
	if err != nil {
		if core.IsCode(err, core.CodeNotFound) {
			return core.Principal{}, core.NewError(core.CodeUnauthenticated, "no admin account exists").WithHint("create one with `elysian admin create`")
		}
		return core.Principal{}, err
	}
	p := UserPrincipal(u)
	p.Channel = core.ChannelLocal
	return p, nil
}

// PrincipalByID resolves a principal for POST /policy/explain: a user by
// id, or a token or agent credential by id (revoked or expired ones are
// refused). Nothing is authenticated or touched.
func (s *Service) PrincipalByID(ctx context.Context, kind core.PrincipalKind, id string) (core.Principal, error) {
	switch kind {
	case core.PrincipalUser:
		u, err := s.opts.Store.GetUser(ctx, id)
		if err != nil {
			return core.Principal{}, err
		}
		return UserPrincipal(u), nil
	case core.PrincipalToken, core.PrincipalAgent:
		t, err := s.opts.Store.GetToken(ctx, id)
		if err != nil {
			return core.Principal{}, err
		}
		now := s.opts.Clock.Now()
		if !t.RevokedAt.IsZero() || (!t.ExpiresAt.IsZero() && !now.Before(t.ExpiresAt)) {
			return core.Principal{}, core.Errorf(core.CodeInvalidArgument, "credential %s is revoked or expired", id)
		}
		p := TokenPrincipal(t)
		if p.Kind != kind {
			return core.Principal{}, core.Errorf(core.CodeNotFound, "no %s %q", kind, id)
		}
		return p, nil
	}
	return core.Principal{}, core.Errorf(core.CodeInvalidArgument, "principal kind must be user, token or agent, not %q", kind)
}

// HasUsers reports whether any account exists.
func (s *Service) HasUsers(ctx context.Context) (bool, error) {
	n, err := s.opts.Store.CountUsers(ctx)
	return n > 0, err
}
