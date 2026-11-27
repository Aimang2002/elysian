package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Aimang2002/operations/internal/api"
	"github.com/Aimang2002/operations/internal/config"
	"github.com/Aimang2002/operations/internal/core"
)

// TestLocalChannel: the local socket handler makes a process of the
// manager's own uid the local admin (channel local), refuses other uids,
// and its requests still pass the policy and the audit. A TCP request is
// never local, whatever it claims (SPEC-0005 3.3).
func TestLocalChannel(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.HTTP.TrustedProxies = []string{"127.0.0.1/32"} })
	h := e.app.API.LocalHandler(os.Getuid())
	do := func(uid int, method, path, body string) *httptest.ResponseRecorder {
		var rd *strings.Reader
		if body == "" {
			rd = strings.NewReader("")
		} else {
			rd = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, "http://ops.local/api/v1"+path, rd)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if uid >= 0 {
			req = req.WithContext(api.WithPeerUID(req.Context(), uid))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	me := do(os.Getuid(), "GET", "/auth/me", "")
	if me.Code != 200 || !strings.Contains(me.Body.String(), `"channel":"local"`) || !strings.Contains(me.Body.String(), `"role":"admin"`) ||
		!strings.Contains(me.Body.String(), `"effective_permissions"`) {
		t.Fatalf("local me: %d %s", me.Code, me.Body.String())
	}
	// The local admin manages tokens (it is a user) and is audited as one.
	tok := do(os.Getuid(), "POST", "/tokens", `{"name":"from-cli","template":"read"}`)
	if tok.Code != 201 || !strings.Contains(tok.Body.String(), `"secret":"ops_pat_`) {
		t.Fatalf("local token create: %d %s", tok.Code, tok.Body.String())
	}
	entries, _ := e.app.State.ListAudit(context.Background(), core.AuditQuery{Limit: 20})
	found := false
	for _, en := range entries {
		if en.Action == "tokens.create" && en.Principal.Kind == core.PrincipalUser && en.Details["channel"] == core.ChannelLocal {
			found = true
		}
	}
	if !found {
		t.Fatalf("audit %+v", entries)
	}
	// Another user's process, or no peer information at all: refused.
	for _, uid := range []int{os.Getuid() + 1, -1} {
		if r := do(uid, "GET", "/units", ""); r.Code != http.StatusForbidden {
			t.Fatalf("uid %d: %d %s", uid, r.Code, r.Body.String())
		}
	}
	// TCP from 127.0.0.1, with and without X-Forwarded-For (127.0.0.1 is
	// a trusted proxy here): never local, so unauthenticated.
	for _, xff := range []string{"", "127.0.0.1", "203.0.113.5"} {
		req, _ := http.NewRequest("GET", e.srv.URL+"/api/v1/units", nil)
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("TCP with X-Forwarded-For %q: %d", xff, res.StatusCode)
		}
	}
}
