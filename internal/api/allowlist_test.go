package api_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/api"
	"github.com/Aimang2002/elysian/internal/app"
	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/core"
)

type logSink struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logSink) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logSink) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// rawGet sends a request as if forwarded for xff ("" for none) and
// returns the status and body.
func rawGet(t *testing.T, e *env, method, path, xff, token, body string) (int, string) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if strings.HasSuffix(path, "/events/stream") && res.StatusCode == 200 {
		return 200, "" // a stream: do not read to the end
	}
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// TestAllowlist is SPEC-0013 C5: with http.allowlist, an address outside
// it gets a bare 403 on every path (API, frontend, login, event stream),
// with or without credentials, and leaves nothing in the database; the
// client address is resolved as for the rate limits; the local socket is
// never limited; the effective list is logged at start.
func TestAllowlist(t *testing.T) {
	login := `{"username":"admin","password":"` + adminPassword + `"}`
	paths := []struct{ method, path, body string }{
		{"GET", "/api/v1/healthz", ""}, {"GET", "/", ""}, {"GET", "/units/local/process/x", ""},
		{"POST", "/api/v1/auth/login", login}, {"GET", "/api/v1/units", ""},
	}

	// Without trusted proxies: the TCP peer (127.0.0.1 here) counts; a
	// forged X-Forwarded-For with an allowed address changes nothing.
	var logs logSink
	e := newEnvWith(t, func(c *config.Config) { c.HTTP.Allowlist = []string{"203.0.113.0/24", "2001:db8::/32"} },
		func(o *app.Options) { o.Logger = slog.New(slog.NewTextHandler(&logs, nil)) })
	tok := e.token(core.ScopeRead, core.TokenKindToken)
	for _, p := range paths {
		for _, xff := range []string{"", "203.0.113.5"} {
			for _, bearer := range []string{"", tok} {
				if st, body := rawGet(t, e, p.method, p.path, xff, bearer, p.body); st != http.StatusForbidden || body != "" {
					t.Fatalf("%s %s (xff %q): %d %q", p.method, p.path, xff, st, body)
				}
			}
		}
	}
	if !strings.Contains(logs.String(), "allowlist=203.0.113.0/24,2001:db8::/32") ||
		!strings.Contains(logs.String(), "trusted_proxies is empty") {
		t.Fatalf("start log: %s", logs.String())
	}
	// Refusals write nothing (no audit, no event).
	a0, _ := records(t, e)
	ev0, _ := e.app.State.CountEvents(context.Background(), core.EventQuery{})
	for i := 0; i < 200; i++ {
		rawGet(t, e, "POST", "/api/v1/auth/login", "", "", `{"username":"admin","password":"wrong"}`)
	}
	a1, _ := records(t, e)
	ev1, _ := e.app.State.CountEvents(context.Background(), core.EventQuery{})
	if a1 != a0 || ev1 != ev0 {
		t.Fatalf("refusals were recorded: audit %d -> %d, events %d -> %d", a0, a1, ev0, ev1)
	}
	if strings.Contains(logs.String(), "msg=\"http request\"") {
		t.Fatal("a refused request was logged one by one")
	}
	// The local socket is not limited (the owner fixes the list from the
	// host).
	req := httptest.NewRequest("GET", "http://elysian.local/api/v1/auth/me", nil)
	req = req.WithContext(api.WithPeerUID(req.Context(), os.Getuid()))
	w := httptest.NewRecorder()
	e.app.API.LocalHandler(os.Getuid()).ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("local socket: %d %s", w.Code, w.Body.String())
	}

	// Behind a trusted proxy: the forwarded client counts.
	e2 := newEnv(t, func(c *config.Config) {
		c.HTTP.Allowlist = []string{"203.0.113.0/24", "2001:db8::/32"}
		c.HTTP.TrustedProxies = []string{"127.0.0.1/32"}
	})
	for _, p := range paths {
		want := 200
		if p.path == "/api/v1/units" {
			want = http.StatusUnauthorized // allowed through, then authentication
		}
		for _, xff := range []string{"203.0.113.5", "2001:db8::7", "198.51.100.1, 203.0.113.5"} {
			if st, body := rawGet(t, e2, p.method, p.path, xff, "", p.body); st != want {
				t.Fatalf("allowed %s %s (xff %q): %d %s", p.method, p.path, xff, st, body)
			}
		}
		for _, xff := range []string{"", "198.51.100.1", "203.0.113.5, 198.51.100.1", "garbage"} {
			if st, body := rawGet(t, e2, p.method, p.path, xff, "", p.body); st != http.StatusForbidden || body != "" {
				t.Fatalf("refused %s %s (xff %q): %d %q", p.method, p.path, xff, st, body)
			}
		}
	}
	// The event stream of an allowed client works; of another, 403.
	tok2 := e2.token(core.ScopeRead, core.TokenKindToken)
	if st, _ := rawGet(t, e2, "GET", "/api/v1/events/stream", "203.0.113.5", tok2, ""); st != 200 {
		t.Fatalf("stream from an allowed address: %d", st)
	}
	if st, _ := rawGet(t, e2, "GET", "/api/v1/events/stream", "198.51.100.1", tok2, ""); st != http.StatusForbidden {
		t.Fatalf("stream from another address: %d", st)
	}
}
