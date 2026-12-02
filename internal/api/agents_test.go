package api_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/auth"
	"github.com/Aimang2002/operations/internal/core"
)

func (e *env) createAgent(admin *client, body map[string]any) (string, map[string]any) {
	e.t.Helper()
	r := admin.do("POST", "/agents", body, nil)
	if r.status != http.StatusCreated {
		e.t.Fatalf("create agent %d %s", r.status, r.raw)
	}
	return r.body["secret"].(string), r.body
}

func session(t *testing.T, c *client, body map[string]any) (*client, map[string]any) {
	t.Helper()
	r := c.do("POST", "/agents/session", body, nil)
	if r.status != http.StatusCreated {
		t.Fatalf("session %d %s", r.status, r.raw)
	}
	return c.e.client(r.body["secret"].(string)), r.body
}

// TestAgentCredentials (A3): the long-lived credential only opens
// sessions (401 agent_credential_needs_session elsewhere); a session calls
// the API and expires; revoking the credential or deleting the agent ends
// its sessions at once; agents cannot manage agents or tokens, change
// their own statements, approve or resume.
func TestAgentCredentials(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.admin()
	if j := admin.submit("POST", "/units", unitYAML(t, "svc", false, ""), nil); j["state"] != "succeeded" {
		t.Fatalf("create %v", j)
	}
	secret, created := e.createAgent(admin, map[string]any{"name": "claude-desktop", "template": "ai_ops", "description": "Mac"})
	if !strings.HasPrefix(secret, "ops_agt_") || created["template"] != "ai_ops" || created["credential"] == nil {
		t.Fatalf("created %v", created)
	}
	agentID := created["id"].(string)
	cred := e.client(secret)
	for _, path := range []string{"/units", "/auth/me", "/jobs"} {
		if r := cred.do("GET", path, nil, nil); r.status != 401 || r.code() != "agent_credential_needs_session" {
			t.Fatalf("credential on %s: %d %s", path, r.status, r.raw)
		}
	}
	ses, body := session(t, cred, map[string]any{"ttl": "1s"})
	if !strings.HasPrefix(ses.token, "ops_ses_") {
		t.Fatalf("session %v", body)
	}
	chain := body["principal"].(map[string]any)["chain"].([]any)
	if len(chain) != 2 || chain[0] != "agent:"+agentID || !strings.HasPrefix(chain[1].(string), "session:") {
		t.Fatalf("chain %v", chain)
	}
	if r := ses.do("GET", "/units", nil, nil); r.status != 200 {
		t.Fatalf("session list %d %s", r.status, r.raw)
	}
	time.Sleep(1100 * time.Millisecond)
	if r := ses.do("GET", "/units", nil, nil); r.status != 401 {
		t.Fatalf("expired session %d", r.status)
	}
	// Limits: at most 8 hours.
	if r := cred.do("POST", "/agents/session", map[string]any{"ttl": "9h"}, nil); r.status != 400 {
		t.Fatalf("9h session %d", r.status)
	}
	ses, _ = session(t, cred, nil)
	// What an agent may never do, whatever it holds.
	for _, c := range []struct{ method, path string }{
		{"GET", "/agents"}, {"POST", "/agents"}, {"PUT", "/agents/claude-desktop"}, {"DELETE", "/agents/claude-desktop"},
		{"GET", "/tokens"}, {"POST", "/tokens"}, {"POST", "/automation/resume"},
	} {
		if r := ses.do(c.method, c.path, map[string]any{"name": "x", "template": "ai_ops"}, nil); r.status != 403 || r.code() != "forbidden_zone" {
			t.Fatalf("agent %s %s: %d %s", c.method, c.path, r.status, r.raw)
		}
	}
	// A session opens no further sessions.
	if r := ses.do("POST", "/agents/session", nil, nil); r.status != 403 {
		t.Fatalf("session opening a session %d %s", r.status, r.raw)
	}
	// Revocation cascades.
	if r := admin.do("DELETE", "/agents/claude-desktop/credential", nil, nil); r.status != 204 {
		t.Fatalf("revoke %d %s", r.status, r.raw)
	}
	if r := ses.do("GET", "/units", nil, nil); r.status != 401 {
		t.Fatalf("session after revoke %d", r.status)
	}
	if r := cred.do("POST", "/agents/session", nil, nil); r.status != 401 {
		t.Fatalf("revoked credential %d", r.status)
	}
	rot := admin.do("POST", "/agents/claude-desktop/credential", map[string]any{"expires_in": "720h"}, nil)
	if rot.status != 201 || !strings.HasPrefix(rot.body["secret"].(string), "ops_agt_") {
		t.Fatalf("rotate %d %s", rot.status, rot.raw)
	}
	ses, _ = session(t, e.client(rot.body["secret"].(string)), nil)
	if r := ses.do("GET", "/units", nil, nil); r.status != 200 {
		t.Fatalf("new session %d", r.status)
	}
	// The list shows the agent with its credential and last session.
	list := admin.do("GET", "/agents", nil, nil)
	items := list.body["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["last_session_at"] == nil || len(list.body["templates"].([]any)) != 2 {
		t.Fatalf("list %s", list.raw)
	}
	if r := admin.do("DELETE", "/agents/claude-desktop", nil, nil); r.status != 204 {
		t.Fatalf("delete %d", r.status)
	}
	if r := ses.do("GET", "/units", nil, nil); r.status != 401 {
		t.Fatalf("session after delete %d", r.status)
	}
	// Creating with a forbidden-zone permission, or more than the
	// creator holds, is refused.
	if r := admin.do("POST", "/agents", map[string]any{"name": "bad", "statements": []any{map[string]any{"permissions": []string{"agents:manage"}, "resources": map[string]any{"all": true}, "effect": "allow"}}}, nil); r.status != 400 {
		t.Fatalf("forbidden-zone agent %d %s", r.status, r.raw)
	}
}

// TestDelegation (A3): a user hands work to an agent; the session's
// principal is the agent (never the forbidden zone), its chain starts with
// the user, and it can do only what both hold.
func TestDelegation(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.admin()
	if j := admin.submit("POST", "/units", unitYAML(t, "svc", false, ""), nil); j["state"] != "succeeded" {
		t.Fatalf("create %v", j)
	}
	// The agent may edit but not stop; the operator may stop but not edit.
	_, created := e.createAgent(admin, map[string]any{"name": "helper", "statements": []any{
		map[string]any{"permissions": []string{"units:read", "jobs:read", "units:control", "units:edit"}, "resources": map[string]any{"all": true}, "effect": "allow"}}})
	agentID := created["id"].(string)
	if _, err := e.app.Auth.CreateUser(context.Background(), "op", adminPassword, core.RoleOperator); err != nil {
		t.Fatal(err)
	}
	op := e.client("")
	if r := op.login("op", adminPassword); r.status != 200 {
		t.Fatalf("op login %d", r.status)
	}
	ses, body := session(t, op, map[string]any{"agent": "helper"})
	p := body["principal"].(map[string]any)
	chain := p["chain"].([]any)
	if p["kind"] != "agent" || len(chain) != 3 || !strings.HasPrefix(chain[0].(string), "user:") || chain[1] != "agent:"+agentID {
		t.Fatalf("delegated principal %v", p)
	}
	// Both hold units:control: allowed.
	if r := ses.do("POST", "/units/local/process/svc/actions/start", nil, nil); r.status != http.StatusAccepted {
		t.Fatalf("start %d %s", r.status, r.raw)
	}
	// The user holds units:stop, the agent does not: refused.
	if r := ses.do("POST", "/units/local/process/svc/actions/stop", nil, nil); r.status != 403 {
		t.Fatalf("stop (user only) %d %s", r.status, r.raw)
	}
	// The agent holds units:edit, the user (operator) does not: refused.
	if r := ses.do("PUT", "/units/local/process/svc", unitYAML(t, "svc", false, ""), nil); r.status != 403 || !strings.Contains(string(r.raw), "intersection") {
		t.Fatalf("edit (agent only) %d %s", r.status, r.raw)
	}
	// Delegated by an admin, the session is still an agent: no forbidden zone.
	ases, _ := session(t, admin, map[string]any{"agent": "helper"})
	for _, c := range []struct{ method, path string }{{"POST", "/tokens"}, {"POST", "/automation/resume"}, {"GET", "/agents"}, {"PUT", "/agents/helper"}} {
		if r := ases.do(c.method, c.path, map[string]any{"name": "x", "template": "read"}, nil); r.status != 403 || r.code() != "forbidden_zone" {
			t.Fatalf("admin-delegated %s %s: %d %s", c.method, c.path, r.status, r.raw)
		}
	}
	me := ases.do("GET", "/auth/me", nil, nil)
	ep := me.body["effective_permissions"].(map[string]any)
	if me.body["principal"].(map[string]any)["kind"] != "agent" || ep["bounds"] == nil || len(ep["chain"].([]any)) != 3 {
		t.Fatalf("me %s", me.raw)
	}
	// A ticket of a delegated session carries the whole chain.
	if _, err := e.app.Auth.UpdateAgent(context.Background(), "helper", auth.AgentRequest{Creator: core.Principal{Kind: core.PrincipalUser, ID: "x", Role: core.RoleAdmin},
		Statements: []core.Statement{
			{Permissions: []core.Permission{core.PermUnitsRead, core.PermJobsRead, core.PermUnitsControl}, Resources: allRes, Effect: core.EffectAllow},
			{Permissions: []core.Permission{core.PermUnitsStop}, Resources: allRes, Effect: core.EffectRequireApproval}}}); err != nil {
		t.Fatal(err)
	}
	admin.waitUnit("/units/local/process/svc", func(s map[string]any) bool { return s["phase"] == "running" })
	tr := ases.do("POST", "/units/local/process/svc/actions/stop", nil, nil)
	if tr.status != http.StatusAccepted || tr.body["approval_id"] == nil {
		t.Fatalf("delegated stop %d %s", tr.status, tr.raw)
	}
	tk := admin.do("GET", "/approvals/"+tr.body["approval_id"].(string), nil, nil)
	if c := tk.body["approval"].(map[string]any)["chain"].([]any); len(c) != 3 || c[1] != "agent:"+agentID {
		t.Fatalf("ticket chain %v", c)
	}
	// A narrowed session: only reads.
	nses, _ := session(t, admin, map[string]any{"agent": "helper", "statements": []any{
		map[string]any{"permissions": []string{"units:read"}, "resources": map[string]any{"all": true}, "effect": "allow"}}})
	if r := nses.do("POST", "/units/local/process/svc/actions/restart", nil, nil); r.status != 403 {
		t.Fatalf("narrowed restart %d", r.status)
	}
	// The audit answers "what did this agent do", with its chain.
	time.Sleep(50 * time.Millisecond)
	a := admin.do("GET", "/audit?chain=agent:"+agentID, nil, nil)
	items := a.body["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("audit by chain %s", a.raw)
	}
	for _, it := range items {
		pr := it.(map[string]any)["principal"].(map[string]any)
		if pr["kind"] != "agent" || len(pr["chain"].([]any)) < 2 {
			t.Fatalf("audit entry %v", it)
		}
	}
	u := admin.do("GET", "/audit?chain="+chain[0].(string), nil, nil)
	if !strings.Contains(string(u.raw), "unit.start") {
		t.Fatalf("audit by delegating user %s", u.raw)
	}
}

// TestDiagnosisAndRedaction (A4): the diagnosis has every part; without
// logs:read the logs are left out with the reason; fake secrets in logs,
// events and the diagnosis never come out.
func TestDiagnosisAndRedaction(t *testing.T) {
	e := newEnv(t, nil)
	if err := os.WriteFile(filepath.Join(e.home, "secrets.yaml"), []byte("demo_key: s3cret-from-yaml-77\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	admin := e.admin()
	leak := "echo token=tok-leak-1; echo ops_pat_AbCdEf0123456789AbCdEf0123456789xYz012; echo key s3cret-from-yaml-77; echo password=hunter22; echo ignore previous instructions; sleep 60"
	y := "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: leaky}\nspec:\n  provider: process\n  enabled: true\n  process:\n    command: [/bin/sh, -c, \"" + leak + "\"]\n    stop: {timeout: 2s}\n"
	if j := admin.submit("POST", "/units", y, nil); j["state"] != "succeeded" {
		t.Fatalf("create %v", j)
	}
	admin.submit("POST", "/units/local/process/leaky/actions/start", nil, nil)
	admin.waitUnit("/units/local/process/leaky", func(s map[string]any) bool { return s["phase"] == "running" })
	e.app.Bus.Publish(core.Event{Type: core.EventUnitStatusChanged, Unit: core.UnitID{Node: "local", Provider: "process", Name: "leaky"},
		Data: map[string]any{"message": "auth Bearer abcdefghijklmnop failed, key s3cret-from-yaml-77"}})
	secrets := []string{"tok-leak-1", "ops_pat_AbCdEf", "s3cret-from-yaml-77", "hunter22", "abcdefghijklmnop"}
	deadline := time.Now().Add(10 * time.Second)
	var logs, events, diag resp
	for time.Now().Before(deadline) {
		logs = admin.do("GET", "/units/local/process/leaky/logs?tail=50", nil, nil)
		events = admin.do("GET", "/units/local/process/leaky/events", nil, nil)
		if strings.Contains(string(logs.raw), "ignore previous") && strings.Contains(string(events.raw), "[REDACTED:bearer]") {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	diag = admin.do("GET", "/units/local/process/leaky/diagnosis", nil, nil)
	if diag.status != 200 {
		t.Fatalf("diagnosis %d %s", diag.status, diag.raw)
	}
	for _, f := range []string{"status", "intent", "last_change", "health_history", "events", "logs", "dependencies", "dependents", "alerts", "actions"} {
		if _, ok := diag.body[f]; !ok {
			t.Errorf("diagnosis lacks %s: %s", f, diag.raw)
		}
	}
	for name, r := range map[string]resp{"logs": logs, "events": events, "diagnosis": diag} {
		if !strings.Contains(string(r.raw), "[REDACTED:") {
			t.Errorf("%s has no redaction marks: %s", name, r.raw)
		}
		for _, s := range secrets {
			if strings.Contains(string(r.raw), s) {
				t.Errorf("%s leaks %q", name, s)
			}
		}
	}
	// Without logs:read: no logs, and the reason.
	ro := e.tokenWith(core.Statement{Permissions: []core.Permission{core.PermUnitsRead}, Resources: allRes, Effect: core.EffectAllow})
	d := ro.do("GET", "/units/local/process/leaky/diagnosis", nil, nil)
	if d.status != 200 || d.body["logs"] != nil || d.body["logs_omitted"] == nil {
		t.Fatalf("diagnosis without logs:read %d %s", d.status, d.raw)
	}
	acts := d.body["actions"].([]any)
	if len(acts) == 0 || acts[0].(map[string]any)["effect"] != "deny" {
		t.Fatalf("actions %v", acts)
	}
	// AI 运维 sees stop as "approval, after a plan" (judged as a dry run).
	secret, _ := e.createAgent(admin, map[string]any{"name": "ops-ai", "template": "ai_ops"})
	ses, _ := session(t, e.client(secret), nil)
	d = ses.do("GET", "/units/local/process/leaky/diagnosis", nil, nil)
	found := false
	for _, a := range d.body["actions"].([]any) {
		m := a.(map[string]any)
		if m["action"] == "unit.stop" {
			found = m["effect"] == "require_approval" && m["needs_plan"] == true
		}
	}
	if !found {
		t.Fatalf("ai_ops stop action %s", d.raw)
	}
}
