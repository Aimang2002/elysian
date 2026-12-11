package api_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/core"
)

func TestUnauthenticatedAndPublic(t *testing.T) {
	e := newEnv(t, nil)
	c := e.client("")
	if r := c.do("GET", "/healthz", nil, nil); r.status != 200 || r.body["status"] != "ok" {
		t.Fatalf("healthz %d %s", r.status, r.raw)
	}
	for _, p := range []string{"/units", "/overview", "/jobs", "/audit", "/auth/me", "/events/stream"} {
		r := c.do("GET", p, nil, nil)
		if r.status != 401 || r.code() != "unauthenticated" {
			t.Errorf("%s: %d %s", p, r.status, r.raw)
		}
		if hint := r.body["error"].(map[string]any)["hint"]; hint == "" || hint == nil {
			t.Errorf("%s: no hint", p)
		}
	}
	if r := e.client("opst_forged").do("GET", "/units", nil, nil); r.status != 401 {
		t.Fatalf("forged token: %d", r.status)
	}
	if r := c.do("GET", "/nope", nil, nil); r.status != 404 || r.code() != "not_found" {
		t.Fatalf("unknown api path: %d %s", r.status, r.raw)
	}
	// Non-API paths serve the embedded frontend (placeholder) with SPA fallback.
	res, err := http.Get(e.srv.URL + "/units/local/process/x")
	if err != nil || res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("static: %v %v", res, err)
	}
	res.Body.Close()
}

func TestSessionLoginCSRFAndLogout(t *testing.T) {
	e := newEnv(t, nil)
	c := e.client("")
	r := c.login("admin", adminPassword)
	if r.status != 200 || c.csrf == "" {
		t.Fatalf("login %d %s", r.status, r.raw)
	}
	var sessionCookie *http.Cookie
	for _, ck := range r.header.Values("Set-Cookie") {
		if strings.HasPrefix(ck, "ops_session=") {
			if !strings.Contains(ck, "HttpOnly") || !strings.Contains(ck, "SameSite=Strict") || strings.Contains(ck, "Secure") {
				t.Fatalf("session cookie flags: %s", ck)
			}
			sessionCookie = &http.Cookie{}
		}
	}
	if sessionCookie == nil || strings.Contains(string(r.raw), adminPassword) {
		t.Fatal("no session cookie, or password echoed")
	}
	me := c.do("GET", "/auth/me", nil, nil)
	if me.status != 200 || me.body["csrf_token"] != c.csrf || me.body["principal"].(map[string]any)["role"] != "admin" {
		t.Fatalf("me %s", me.raw)
	}
	csrf := c.csrf
	c.csrf = ""
	if r := c.do("POST", "/tokens", map[string]any{"name": "x", "scopes": []string{"read"}}, nil); r.status != 403 || r.code() != "csrf_token_invalid" {
		t.Fatalf("write without csrf: %d %s", r.status, r.raw)
	}
	c.csrf = "wrong"
	if r := c.do("POST", "/tokens", map[string]any{"name": "x", "scopes": []string{"read"}}, nil); r.code() != "csrf_token_invalid" {
		t.Fatalf("write with wrong csrf: %s", r.raw)
	}
	c.csrf = csrf
	tok := c.do("POST", "/tokens", map[string]any{"name": "ci", "scopes": []string{"read"}, "expires_in": "1h"}, nil)
	if tok.status != 201 || !strings.HasPrefix(tok.body["secret"].(string), "ops_pat_") || tok.body["expires_at"] == nil {
		t.Fatalf("create token %d %s", tok.status, tok.raw)
	}
	list := c.do("GET", "/tokens", nil, nil)
	if strings.Contains(string(list.raw), tok.body["secret"].(string)) || len(list.body["items"].([]any)) != 1 {
		t.Fatalf("token list leaks or misses: %s", list.raw)
	}
	if r := c.do("POST", "/auth/logout", nil, nil); r.status != 204 {
		t.Fatalf("logout %d %s", r.status, r.raw)
	}
	if r := c.do("GET", "/auth/me", nil, nil); r.status != 401 {
		t.Fatalf("after logout %d", r.status)
	}
	// The created token works, and revoking it (as admin) stops it.
	ro := e.client(tok.body["secret"].(string))
	if r := ro.do("GET", "/units", nil, nil); r.status != 200 {
		t.Fatal(r.status)
	}
	// An admin token cannot manage tokens (forbidden zone); an admin
	// session can.
	adminTok := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	if r := adminTok.do("DELETE", "/tokens/"+tok.body["id"].(string), nil, nil); r.status != 403 {
		t.Fatalf("revoke by a token %d %s", r.status, r.raw)
	}
	admin := e.client("")
	admin.login("admin", adminPassword)
	if r := admin.do("DELETE", "/tokens/"+tok.body["id"].(string), nil, nil); r.status != 204 {
		t.Fatalf("revoke %d %s", r.status, r.raw)
	}
	if r := ro.do("GET", "/units", nil, nil); r.status != 401 {
		t.Fatalf("revoked token still works: %d", r.status)
	}
}

func TestChangePassword(t *testing.T) {
	e := newEnv(t, nil)
	c := e.client("")
	c.login("admin", adminPassword)
	other := e.client("")
	other.login("admin", adminPassword)
	if r := c.do("POST", "/auth/password", map[string]string{"current_password": "nope nope nope", "new_password": "a brand new password"}, nil); r.status != 400 {
		t.Fatalf("wrong current: %d %s", r.status, r.raw)
	}
	if r := c.do("POST", "/auth/password", map[string]string{"current_password": adminPassword, "new_password": "short"}, nil); r.status != 400 {
		t.Fatalf("weak new: %d %s", r.status, r.raw)
	}
	if r := c.do("POST", "/auth/password", map[string]string{"current_password": adminPassword, "new_password": "a brand new password"}, nil); r.status != 204 {
		t.Fatalf("change: %d %s", r.status, r.raw)
	}
	if r := c.do("GET", "/auth/me", nil, nil); r.status != 200 {
		t.Fatalf("calling session ended: %d", r.status)
	}
	if r := other.do("GET", "/auth/me", nil, nil); r.status != 401 {
		t.Fatalf("other session survived: %d", r.status)
	}
	if r := e.client("").login("admin", "a brand new password"); r.status != 200 {
		t.Fatalf("login with new password: %d", r.status)
	}
	tok := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	if r := tok.do("POST", "/auth/password", map[string]string{"current_password": "x", "new_password": "a brand new password"}, nil); r.status != 403 {
		t.Fatalf("token principal: %d", r.status)
	}
}

func TestLoginLockout(t *testing.T) {
	e := newEnv(t, nil)
	c := e.client("")
	for i := 1; i <= 5; i++ {
		r := c.login("admin", "wrong password!")
		want := 401
		if i == 5 {
			want = 429
		}
		if r.status != want {
			t.Fatalf("attempt %d: %d %s", i, r.status, r.raw)
		}
	}
	r := c.login("admin", adminPassword)
	if r.status != 429 || r.code() != "login_locked" || r.header.Get("Retry-After") == "" {
		t.Fatalf("locked login: %d %s", r.status, r.raw)
	}
	evs, _ := e.app.State.ListEvents(context.Background(), core.EventQuery{Types: []core.EventType{core.EventAuthFailed}})
	time.Sleep(300 * time.Millisecond)
	evs, _ = e.app.State.ListEvents(context.Background(), core.EventQuery{Types: []core.EventType{core.EventAuthFailed}})
	if len(evs) < 5 {
		t.Fatalf("auth.failed events: %d", len(evs))
	}
	// The attempt after the lock is only counted (SPEC-0012 3.2): five
	// records, the last being the failure that locked the source.
	audit, _ := e.app.State.ListAudit(context.Background(), core.AuditQuery{})
	logins := 0
	for _, a := range audit {
		if a.Action == "auth.login" {
			logins++
		}
	}
	if logins != 5 || audit[0].Action != "auth.login" || !strings.Contains(audit[0].Result, "login_locked") {
		t.Fatalf("login attempts not audited: %+v", audit[0])
	}
	for _, a := range audit {
		if strings.Contains(a.Reason+a.Result, "wrong password") {
			t.Fatal("password in audit")
		}
	}
}

func TestClientIPAndTrustedProxies(t *testing.T) {
	// Untrusted: X-Forwarded-For is ignored, so spoofing it does not
	// escape the lockout.
	e := newEnv(t, nil)
	c := e.client("")
	for i := 0; i < 5; i++ {
		c.do("POST", "/auth/login", map[string]string{"username": "admin", "password": "wrong password!"}, map[string]string{"X-Forwarded-For": "198.51.100." + string(rune('1'+i))})
	}
	if r := c.do("POST", "/auth/login", map[string]string{"username": "admin", "password": adminPassword}, map[string]string{"X-Forwarded-For": "203.0.113.9"}); r.code() != "login_locked" {
		t.Fatalf("spoofed X-Forwarded-For bypassed the lockout: %s", r.raw)
	}
	// Trusted loopback proxy: the forwarded client is used.
	e2 := newEnv(t, func(c *config.Config) { c.HTTP.TrustedProxies = []string{"127.0.0.1/32"} })
	c2 := e2.client("")
	for i := 0; i < 5; i++ {
		c2.do("POST", "/auth/login", map[string]string{"username": "admin", "password": "wrong password!"}, map[string]string{"X-Forwarded-For": "198.51.100.7"})
	}
	if r := c2.do("POST", "/auth/login", map[string]string{"username": "admin", "password": adminPassword}, map[string]string{"X-Forwarded-For": "198.51.100.8"}); r.status != 200 {
		t.Fatalf("other forwarded client locked: %d %s", r.status, r.raw)
	}
	if r := c2.do("POST", "/auth/login", map[string]string{"username": "admin", "password": adminPassword}, map[string]string{"X-Forwarded-For": "198.51.100.7"}); r.code() != "login_locked" {
		t.Fatalf("forwarded client not locked: %s", r.raw)
	}
}

func TestScopesAndPolicy(t *testing.T) {
	e := newEnv(t, nil)
	// A person: tokens cannot define what a unit executes (SPEC-0012).
	admin := e.admin()
	if j := admin.submit("POST", "/units", unitYAML(t, "svc", false, ""), nil); j["state"] != "succeeded" {
		t.Fatalf("create %v", j)
	}
	admin.waitUnit("/units/local/process/svc", func(s map[string]any) bool { return s["phase"] == "stopped" })

	ro := e.client(e.token(core.ScopeRead, core.TokenKindToken))
	if r := ro.do("GET", "/units/local/process/svc", nil, nil); r.status != 200 {
		t.Fatalf("read: %d", r.status)
	}
	r := ro.do("POST", "/units/local/process/svc/actions/start", map[string]any{"reason": "try"}, nil)
	if r.status != 403 || r.code() != "forbidden" {
		t.Fatalf("read-only start: %d %s", r.status, r.raw)
	}
	if r := ro.do("POST", "/tokens", map[string]any{"name": "x", "scopes": []string{"admin"}}, nil); r.status != 403 {
		t.Fatalf("read-only token creation: %d", r.status)
	}
	op := e.client(e.token(core.ScopeOperate, core.TokenKindToken))
	if r := op.do("POST", "/units", unitYAML(t, "other", false, ""), nil); r.status != 403 {
		t.Fatalf("operate scope create (R3): %d %s", r.status, r.raw)
	}
	if j := op.submit("POST", "/units/local/process/svc/actions/start", map[string]any{"reason": "operate"}, nil); j["state"] != "succeeded" {
		t.Fatalf("operate start: %v", j)
	}
	agent := e.client(e.legacyAgentToken())
	if r := agent.do("GET", "/tokens", nil, nil); r.status != 403 {
		t.Fatalf("agent token management: %d", r.status)
	}
	// The denial was audited with principal and reason.
	audit := admin.do("GET", "/audit?principal="+principalID(ro), nil, nil)
	items := audit.body["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("denial not audited: %s", audit.raw)
	}
	first := items[len(items)-1].(map[string]any)
	if first["decision"] != "deny" || !strings.Contains(first["result"].(string), "403") {
		t.Fatalf("audit entry %v", first)
	}
}

func principalID(c *client) string {
	r := c.do("GET", "/auth/me", nil, nil)
	return r.body["principal"].(map[string]any)["id"].(string)
}

func TestDryRunIdempotencyAuditAndProtected(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	// A person defines the unit: tokens cannot define what a unit
	// executes (SPEC-0012).
	e.admin().submit("POST", "/units", unitYAML(t, "svc", false, "  protected: true\n"), nil)
	path := "/units/local/process/svc"
	admin.waitUnit(path, func(s map[string]any) bool { return s["phase"] == "stopped" })

	dry := admin.do("POST", path+"/actions/start?dry_run=true", map[string]any{"reason": "check"}, nil)
	if dry.status != 202 || dry.body["state"] != "planned" || dry.body["plan"] == nil {
		t.Fatalf("dry run %d %s", dry.status, dry.raw)
	}
	time.Sleep(500 * time.Millisecond)
	if st := admin.do("GET", path, nil, nil).body["status"].(map[string]any); st["phase"] != "stopped" {
		t.Fatalf("dry run executed: %v", st)
	}
	if r := admin.do("GET", "/jobs/"+dry.body["id"].(string), nil, nil); r.status != 404 {
		t.Fatalf("dry run persisted: %d", r.status)
	}

	key := map[string]string{"Idempotency-Key": "start-once"}
	r1 := admin.do("POST", path+"/actions/start", map[string]any{"reason": "first"}, key)
	r2 := admin.do("POST", path+"/actions/start", map[string]any{"reason": "first"}, key)
	if r1.status != 202 || r2.status != 202 || r1.body["id"] != r2.body["id"] {
		t.Fatalf("idempotency: %s / %s", r1.raw, r2.raw)
	}
	admin.waitJob(r1.body["id"].(string))
	jobs := admin.do("GET", "/jobs?unit=local/process/svc&state=succeeded,failed,queued,running", nil, nil)
	starts := 0
	for _, it := range jobs.body["items"].([]any) {
		j := it.(map[string]any)
		if j["action"] == "unit.start" && j["principal"].(map[string]any)["kind"] == "token" {
			starts++
		}
	}
	if starts != 1 {
		t.Fatalf("start executed %d times", starts)
	}

	// Protected: stop needs confirm (dry run reports it instead).
	pdry := admin.do("POST", path+"/actions/stop", map[string]any{"dry_run": true}, nil)
	if pdry.status != 202 || !slices.Contains(toStrings(pdry.body["plan"].(map[string]any)["confirm_required"]), "svc") {
		t.Fatalf("dry stop: %s", pdry.raw)
	}
	if r := admin.do("POST", path+"/actions/stop", map[string]any{"reason": "no confirm"}, nil); r.status != 428 || r.code() != "confirmation_required" {
		t.Fatalf("stop without confirm: %d %s", r.status, r.raw)
	}
	if j := admin.submit("POST", path+"/actions/stop", map[string]any{"reason": "maintenance", "confirm": "svc"}, nil); j["state"] != "succeeded" {
		t.Fatalf("confirmed stop %v", j)
	}
	st := admin.waitUnit(path, func(s map[string]any) bool { return s["sync"] == "ok" || s["sync"] == "held" })
	_ = st

	// Every mutation is in the audit log with principal and reason.
	audit := admin.do("GET", "/audit?unit=local/process/svc", nil, nil)
	var reasons []string
	for _, it := range audit.body["items"].([]any) {
		a := it.(map[string]any)
		if a["principal"].(map[string]any)["kind"] == "" {
			t.Fatalf("audit without principal %v", a)
		}
		if s, ok := a["reason"].(string); ok {
			reasons = append(reasons, s)
		}
	}
	for _, want := range []string{"first", "maintenance", "no confirm"} {
		if !slices.Contains(reasons, want) {
			t.Fatalf("reason %q missing from audit: %v", want, reasons)
		}
	}
}

func toStrings(v any) []string {
	var out []string
	if l, ok := v.([]any); ok {
		for _, x := range l {
			out = append(out, x.(string))
		}
	}
	return out
}

func TestBatchOrderAndValidation(t *testing.T) {
	e := newEnv(t, nil)
	// A person: tokens cannot define what a unit executes (SPEC-0012).
	admin := e.admin()
	admin.submit("POST", "/units", unitYAML(t, "db", false, ""), nil)
	admin.submit("POST", "/units", unitYAML(t, "api", false, "  depends_on: [db]\n"), nil)
	admin.submit("POST", "/units", unitYAML(t, "web", false, "  depends_on: [{unit: api, condition: started}]\n"), nil)
	for _, n := range []string{"db", "api", "web"} {
		admin.waitUnit("/units/local/process/"+n, func(s map[string]any) bool { return s["phase"] == "stopped" })
	}
	// A cyclic spec is rejected when saved.
	cyc := admin.do("PUT", "/units/local/process/db", unitYAML(t, "db", false, "  depends_on: [web]\n"), nil)
	if cyc.status != 422 || cyc.code() != "dependency_cycle" {
		t.Fatalf("cyclic update: %d %s", cyc.status, cyc.raw)
	}
	bad := admin.do("POST", "/units", "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: bad}\nspec:\n  provider: process\n  process: {comand: [x]}\n", nil)
	if bad.status != 422 || bad.code() != "validation_failed" || !strings.Contains(string(bad.raw), "process.comand") {
		t.Fatalf("invalid spec: %d %s", bad.status, bad.raw)
	}
	plan := admin.do("POST", "/actions/batch", map[string]any{"action": "start", "targets": map[string]any{"group": "g"}, "dry_run": true}, nil)
	layers := plan.body["plan"].(map[string]any)["layers"].([]any)
	if len(layers) != 3 || layers[0].([]any)[0].(map[string]any)["unit"] != "local/process/db" || layers[2].([]any)[0].(map[string]any)["unit"] != "local/process/web" {
		t.Fatalf("plan %s", plan.raw)
	}
	j := admin.submit("POST", "/actions/batch", map[string]any{"action": "start", "targets": map[string]any{"ids": []string{"web", "local/process/api", "db"}}, "reason": "stack"}, nil)
	if j["state"] != "succeeded" {
		t.Fatalf("batch %v", j)
	}
	var started []time.Time
	for _, n := range []string{"db", "api", "web"} {
		st := admin.waitUnit("/units/local/process/"+n, func(s map[string]any) bool { return s["phase"] == "running" })
		ts, _ := time.Parse(time.RFC3339Nano, st["started_at"].(string))
		started = append(started, ts)
	}
	if started[0].After(started[1]) || started[1].After(started[2]) {
		t.Fatalf("start order %v", started)
	}
	admin.submit("POST", "/actions/batch", map[string]any{"action": "stop", "targets": map[string]any{"all": true}}, nil)
	if r := admin.do("POST", "/actions/batch", map[string]any{"action": "start", "targets": map[string]any{}}, nil); r.status != 400 {
		t.Fatalf("empty selection: %d", r.status)
	}
}

func TestDeleteStopsFirstAndLogsStatsOverview(t *testing.T) {
	e := newEnv(t, nil)
	// A person: tokens cannot define what a unit executes (SPEC-0012).
	admin := e.admin()
	admin.submit("POST", "/units", unitYAML(t, "svc", true, ""), nil)
	path := "/units/local/process/svc"
	st := admin.waitUnit(path, func(s map[string]any) bool { return s["phase"] == "running" })
	pid := int(st["pid"].(float64))

	logs := admin.do("GET", path+"/logs?tail=5", nil, nil)
	if logs.status != 200 || len(logs.body["lines"].([]any)) == 0 {
		t.Fatalf("logs %d %s", logs.status, logs.raw)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		s := admin.do("GET", path+"/stats", nil, nil)
		if len(s.body["samples"].([]any)) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no stats samples: %s", s.raw)
		}
		time.Sleep(200 * time.Millisecond)
	}
	ov := admin.do("GET", "/overview", nil, nil)
	if ov.body["counts"].(map[string]any)["total"].(float64) != 1 || ov.body["boot"] == nil {
		t.Fatalf("overview %s", ov.raw)
	}
	if r := admin.do("GET", "/providers", nil, nil); !strings.Contains(string(r.raw), `"kind":"process"`) {
		t.Fatalf("providers %s", r.raw)
	}
	if r := admin.do("GET", path+"/events?limit=2", nil, nil); r.status != 200 || r.body["next_cursor"] == nil {
		t.Fatalf("events page %s", r.raw)
	}

	j := admin.submit("DELETE", path+"?reason=cleanup", nil, nil)
	if j["state"] != "succeeded" {
		t.Fatalf("delete %v", j)
	}
	if _, err := os.Stat(filepath.Join(e.home, "units.d", "svc.yaml")); !os.IsNotExist(err) {
		t.Fatal("spec file kept")
	}
	if m, _ := os.ReadFile("/proc/" + itoa(pid) + "/stat"); len(m) > 0 && !strings.Contains(string(m), ") Z") {
		t.Fatalf("process %d still running after delete", pid)
	}
	deadline = time.Now().Add(5 * time.Second)
	for admin.do("GET", path, nil, nil).status != 404 {
		if time.Now().After(deadline) {
			t.Fatal("unit still listed")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func itoa(n int) string {
	return strings.TrimSpace(strings.Repeat(" ", 0) + func() string { return fmtInt(n) }())
}

func fmtInt(n int) string {
	b, _ := yaml.Marshal(n)
	return strings.TrimSpace(string(b))
}

func TestSSEStreamAndReplay(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	// A person defines the unit: tokens cannot define what a unit
	// executes (SPEC-0012).
	e.admin().submit("POST", "/units", unitYAML(t, "svc", false, ""), nil)
	path := "/units/local/process/svc"
	admin.waitUnit(path, func(s map[string]any) bool { return s["phase"] == "stopped" })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, status := admin.openSSE(ctx, "/events/stream?unit=local/process/svc&type=unit.phase_changed", nil)
	if status != 200 {
		t.Fatal(status)
	}
	time.Sleep(200 * time.Millisecond)
	admin.submit("POST", path+"/actions/start", nil, nil)
	var phaseID string
	deadline := time.After(10 * time.Second)
	pings := 0
	for phaseID == "" || pings == 0 {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatal("stream closed")
			}
			if ev.typ == "comment" && ev.data == "ping" {
				pings++
			}
			if ev.typ == "unit.phase_changed" && strings.Contains(ev.data, `"to":"running"`) {
				phaseID = ev.id
			}
		case <-deadline:
			t.Fatalf("no phase change / heartbeat (pings %d)", pings)
		}
	}
	cancel()

	// Reconnect with Last-Event-ID just before that event: it is replayed.
	before := mustUint(phaseID) - 1
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	ch2, _ := admin.openSSE(ctx2, "/events/stream?unit=local/process/svc", map[string]string{"Last-Event-ID": itoa(int(before))})
	select {
	case ev := <-ch2:
		if ev.id != phaseID {
			t.Fatalf("replay started with %+v, want id %s", ev, phaseID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing replayed")
	}

	// Log follow over SSE.
	ctx3, cancel3 := context.WithCancel(context.Background())
	defer cancel3()
	lch, _ := admin.openSSE(ctx3, path+"/logs?follow=1&tail=1", nil)
	got := 0
	timeout := time.After(10 * time.Second)
	for got < 3 {
		select {
		case ev := <-lch:
			if ev.typ == "line" && strings.Contains(ev.data, "tick") {
				got++
			}
		case <-timeout:
			t.Fatalf("log follow delivered %d lines", got)
		}
	}
}

func mustUint(s string) uint64 {
	n, _ := strconv.ParseUint(s, 10, 64)
	return n
}

func TestRequestLimits(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.HTTP.MaxBodyBytes = 1024 })
	admin := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	big := strings.Repeat("x", 4096)
	// (An admin token cannot manage tokens since M3: the forbidden zone.)
	if r := admin.do("POST", "/actions/batch", map[string]any{"action": "start", "reason": big, "targets": map[string]any{"all": true}}, nil); r.status != 413 || r.code() != "payload_too_large" {
		t.Fatalf("big body: %d %s", r.status, r.raw)
	}
	if r := admin.do("POST", "/actions/batch", map[string]any{"action": "start", "targets": map[string]any{"all": true}, "extra": 1}, nil); r.status != 400 {
		t.Fatalf("unknown field: %d", r.status)
	}
	if r := admin.do("POST", "/actions/batch", "action: start\n", nil); r.status != 400 {
		t.Fatalf("wrong content type: %d", r.status)
	}
	if r := admin.do("GET", "/units?limit=0", nil, nil); r.status != 400 {
		t.Fatalf("bad limit: %d", r.status)
	}
	e2 := newEnv(t, func(c *config.Config) { c.HTTP.RateLimit, c.HTTP.RateBurst = 1, 3 })
	c := e2.client(e2.token(core.ScopeRead, core.TokenKindToken))
	limited := false
	for i := 0; i < 10; i++ {
		if r := c.do("GET", "/units", nil, nil); r.status == 429 && r.code() == "rate_limited" {
			limited = true
		}
	}
	if !limited {
		t.Fatal("rate limit not enforced")
	}
}

// TestSpecProblemsEvents: the problem set is announced whenever it
// changes, and /overview agrees each time.
func TestSpecProblemsEvents(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	sub := e.app.Bus.Subscribe("test", 100, func(ev core.Event) bool { return ev.Type == core.EventSpecProblems })
	defer sub.Close()
	path := filepath.Join(e.home, "units.d", "broken.yaml")
	expect := func(step string, want int) {
		t.Helper()
		select {
		case ev := <-sub.C():
			if ev.Data["count"] != want {
				t.Fatalf("%s: event %+v, want count %d", step, ev.Data, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: no spec.problems_changed event", step)
		}
		ov := admin.do("GET", "/overview", nil, nil)
		if got := len(ov.body["spec_problems"].([]any)); got != want {
			t.Fatalf("%s: /overview has %d problems, want %d", step, got, want)
		}
	}
	if err := os.WriteFile(path, []byte("apiVersion: ops/v1\nkind: Unit\nmetadata: {name: broken\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	expect("invalid file", 1)
	if err := os.WriteFile(path, []byte(unitYAML(t, "broken", false, "")), 0o640); err != nil {
		t.Fatal(err)
	}
	expect("file fixed", 0)
	if err := os.WriteFile(path, []byte("kind: [\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	expect("invalid again", 1)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	expect("invalid file deleted", 0)
	// The event was persisted with the full list.
	time.Sleep(300 * time.Millisecond)
	evs, _ := e.app.State.ListEvents(context.Background(), core.EventQuery{Types: []core.EventType{core.EventSpecProblems}})
	if len(evs) != 4 {
		t.Fatalf("persisted %d spec.problems_changed events", len(evs))
	}
}

// TestRoutesMatchOpenAPI keeps the router and api/openapi.yaml in sync.
func TestRoutesMatchOpenAPI(t *testing.T) {
	e := newEnv(t, nil)
	data, err := os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	// spec holds each documented operation's x-ops-risk and
	// x-ops-permission, keyed by "METHOD /path".
	spec := map[string][2]string{}
	planned := map[string]bool{}
	for p, ops := range doc.Paths {
		for m, raw := range ops {
			op, ok := raw.(map[string]any)
			if !ok || m == "parameters" {
				continue
			}
			key := strings.ToUpper(m) + " " + p
			// Docs first: a documented operation not implemented yet is
			// marked x-ops-status: planned; the implementing commit removes
			// the marker (checked below).
			switch status, _ := op["x-ops-status"].(string); status {
			case "planned":
				planned[key] = true
				continue
			case "":
			default:
				t.Errorf("%s: x-ops-status %q (only planned is allowed)", key, status)
			}
			if _, old := op["x-ops-planned"]; old {
				t.Errorf("%s: x-ops-planned is replaced by x-ops-status: planned", key)
			}
			for _, f := range []string{"summary", "description", "x-ops-risk", "x-ops-permission", "operationId"} {
				if v, _ := op[f].(string); strings.TrimSpace(v) == "" {
					t.Errorf("%s: missing %s", key, f)
				}
			}
			risk, _ := op["x-ops-risk"].(string)
			perm, _ := op["x-ops-permission"].(string)
			// Every operation needs a permission of the vocabulary (or
			// none, for the operations every principal may use on itself);
			// ADR-0014 section 6 makes the annotation mandatory.
			if perm != "" && perm != string(core.PermNone) && !core.Permission(perm).Known() {
				t.Errorf("%s: x-ops-permission %q is not in the vocabulary (version %d)", key, perm, core.PermissionsVersion)
			}
			spec[key] = [2]string{risk, perm}
		}
	}
	seen := map[string]bool{}
	for _, rt := range e.app.API.Routes() {
		key := rt.Method + " " + rt.Path
		seen[key] = true
		doc, ok := spec[key]
		if !ok {
			if planned[key] {
				t.Errorf("route %s exists: remove x-ops-status: planned from openapi.yaml in the implementing commit", key)
			} else {
				t.Errorf("route %s is not in openapi.yaml", key)
			}
			continue
		}
		if doc[0] != rt.Risk {
			t.Errorf("%s: x-ops-risk %s, router %s", key, doc[0], rt.Risk)
		}
		if doc[1] != rt.Permission {
			t.Errorf("%s: x-ops-permission %s, router %s", key, doc[1], rt.Permission)
		}
	}
	for key := range spec {
		if !seen[key] {
			t.Errorf("openapi operation %s has no route", key)
		}
	}
}
