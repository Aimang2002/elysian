package auth

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/store/sqlite"
)

// testClock is a settable clock; only Now is used by this package.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}
func (c *testClock) Advance(d time.Duration) { c.mu.Lock(); c.now = c.now.Add(d); c.mu.Unlock() }
func (c *testClock) AfterFunc(d time.Duration, f func()) core.Timer {
	return core.SystemClock{}.AfterFunc(d, f)
}
func (c *testClock) NewTicker(d time.Duration) core.Ticker { return core.SystemClock{}.NewTicker(d) }

var fast = Params{Memory: 64, Time: 1, Threads: 1, KeyLen: 32, SaltLen: 16}

func newService(t *testing.T) (*Service, *testClock) {
	t.Helper()
	st, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "ops.db"), core.SystemClock{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	clk := &testClock{now: time.Now()}
	s, err := New(Options{Store: st, Clock: clk, Params: fast, SessionTTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	return s, clk
}

func TestPasswordHash(t *testing.T) {
	h, err := HashPassword("correct horse battery", fast)
	if err != nil || !strings.HasPrefix(h, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Fatalf("%s %v", h, err)
	}
	if ok, err := VerifyPassword("correct horse battery", h); !ok || err != nil {
		t.Fatal("verify failed")
	}
	if ok, _ := VerifyPassword("wrong", h); ok {
		t.Fatal("wrong password accepted")
	}
	h2, _ := HashPassword("correct horse battery", fast)
	if h == h2 {
		t.Fatal("salt not random")
	}
	if _, err := VerifyPassword("x", "$bcrypt$..."); err == nil {
		t.Fatal("bad format accepted")
	}
	// The minimum is 8 characters: 7 is rejected, exactly 8 is accepted.
	if CheckPasswordPolicy("1234567") == nil || CheckPasswordPolicy("12345678") != nil {
		t.Fatal("password minimum length must be exactly 8 characters")
	}
	if CheckPasswordPolicy("short") == nil || CheckPasswordPolicy("long enough pw") != nil {
		t.Fatal("policy")
	}
}

func TestLoginSessionCSRFAndLockout(t *testing.T) {
	ctx := context.Background()
	s, clk := newService(t)
	if _, err := s.CreateUser(ctx, "admin", "short", core.RoleAdmin); !core.IsCode(err, core.CodeInvalidArgument) {
		t.Fatalf("weak password: %v", err)
	}
	if _, err := s.CreateUser(ctx, "admin", "a long password", core.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	res, _, err := s.Login(ctx, "admin", "a long password", "10.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Principal.Kind != core.PrincipalUser || res.Principal.Role != core.RoleAdmin || res.Secret == "" || res.CSRFToken == "" {
		t.Fatalf("%+v", res)
	}
	p, sess, err := s.AuthenticateSession(ctx, res.Secret)
	if err != nil || p.Name != "admin" {
		t.Fatalf("%+v %v", p, err)
	}
	if !CheckCSRF(sess, res.CSRFToken) || CheckCSRF(sess, "nope") || CheckCSRF(sess, "") {
		t.Fatal("csrf check")
	}
	if _, _, err := s.AuthenticateSession(ctx, "forged"); !core.IsCode(err, core.CodeUnauthenticated) {
		t.Fatal(err)
	}
	clk.Advance(2 * time.Hour)
	if _, _, err := s.AuthenticateSession(ctx, res.Secret); !core.IsCode(err, core.CodeUnauthenticated) {
		t.Fatal("expired session accepted")
	}

	// Unknown users and wrong passwords give the same error.
	_, _, e1 := s.Login(ctx, "ghost", "whatever pw", "10.0.0.2")
	_, _, e2 := s.Login(ctx, "admin", "wrong pw xx", "10.0.0.2")
	if core.AsError(e1).Message != core.AsError(e2).Message {
		t.Fatal("login errors reveal whether the user exists")
	}
	// 5 failures lock the source for 5 minutes, even for the right password.
	var locked bool
	for i := 0; i < 3; i++ {
		_, locked, _ = s.Login(ctx, "admin", "wrong pw xx", "10.0.0.2")
	}
	if !locked {
		t.Fatal("fifth failure did not lock")
	}
	_, _, err = s.Login(ctx, "admin", "a long password", "10.0.0.2")
	if !core.IsCode(err, core.CodeLoginLocked) || core.AsError(err).Details["retry_after_seconds"] == nil {
		t.Fatalf("locked source logged in: %v", err)
	}
	if _, _, err := s.Login(ctx, "admin", "a long password", "10.0.0.3"); err != nil {
		t.Fatal("other source affected by lockout")
	}
	clk.Advance(5*time.Minute + time.Second)
	if _, _, err := s.Login(ctx, "admin", "a long password", "10.0.0.2"); err != nil {
		t.Fatalf("lock not lifted: %v", err)
	}

	// Changing the password ends sessions.
	res, _, _ = s.Login(ctx, "admin", "a long password", "10.0.0.1")
	if err := s.SetPassword(ctx, "admin", "another long password"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AuthenticateSession(ctx, res.Secret); err == nil {
		t.Fatal("session survived a password change")
	}
}

func TestTokens(t *testing.T) {
	ctx := context.Background()
	s, clk := newService(t)
	tok, secret, err := s.CreateToken(ctx, TokenRequest{Name: "ci", Scopes: []core.Scope{core.ScopeRead}, ExpiresIn: time.Hour, CreatedBy: "user:u1"})
	if err != nil || !strings.HasPrefix(secret, PATPrefix) || !ValidPAT(secret) || tok.SecretHash == secret {
		t.Fatalf("%+v %v", tok, err)
	}
	p, err := s.AuthenticateToken(ctx, secret, "10.0.0.1")
	if err != nil || p.Kind != core.PrincipalToken || !p.HasScope(core.ScopeRead) || p.TokenID != tok.ID {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := s.AuthenticateToken(ctx, secret+"x", ""); !core.IsCode(err, core.CodeUnauthenticated) {
		t.Fatal("tampered token accepted")
	}
	clk.Advance(2 * time.Hour)
	if _, err := s.AuthenticateToken(ctx, secret, "10.0.0.1"); !core.IsCode(err, core.CodeUnauthenticated) {
		t.Fatal("expired token accepted")
	}
	// New agent-kind tokens are refused (agents replace them); an existing
	// one still authenticates as an agent.
	if _, _, err := s.CreateToken(ctx, TokenRequest{Name: "bot", Kind: core.TokenKindAgent, Scopes: []core.Scope{core.ScopeOperate}}); !core.IsCode(err, core.CodeInvalidArgument) ||
		!strings.Contains(core.AsError(err).Hint, "/agents") {
		t.Fatalf("agent-kind token created: %v", err)
	}
	asecret, _ := NewPAT()
	agent := core.Token{ID: "t_old_agent", Name: "bot", Kind: core.TokenKindAgent, SecretHash: HashSecret(asecret), Scopes: []core.Scope{core.ScopeOperate},
		Statements: core.TemplateStatements(core.TemplateOperate), Template: core.TemplateOperate, Format: core.TokenFormatPAT, CreatedAt: clk.now, ExpiresAt: clk.now.Add(time.Hour)}
	if err := s.opts.Store.CreateToken(ctx, agent); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.AuthenticateToken(ctx, asecret, ""); p.Kind != core.PrincipalAgent {
		t.Fatalf("agent principal %+v", p)
	}
	if err := s.RevokeToken(ctx, agent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AuthenticateToken(ctx, asecret, ""); !core.IsCode(err, core.CodeUnauthenticated) {
		t.Fatal("revoked token accepted")
	}
	for _, bad := range []TokenRequest{{Name: "", Scopes: []core.Scope{core.ScopeRead}}, {Name: "x"}, {Name: "x", Scopes: []core.Scope{"root"}}, {Name: "x", Kind: "robot", Scopes: []core.Scope{core.ScopeRead}}} {
		if _, _, err := s.CreateToken(ctx, bad); !core.IsCode(err, core.CodeInvalidArgument) {
			t.Errorf("%+v accepted", bad)
		}
	}
	reg := NewRegistry(s)
	tp, _ := reg.Get(TokenKind)
	if _, err := tp.Authenticate(ctx, core.Credentials{Kind: "token", Token: "opst_nope"}); err == nil {
		t.Fatal("registry token provider accepted junk")
	}
}
