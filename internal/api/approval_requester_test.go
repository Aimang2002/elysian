package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/auth"
	"github.com/Aimang2002/elysian/internal/core"
)

// TestApprovalJudgesTheRequesterAsItIsNow (SPEC-0014 2.2): approving a
// ticket re-reads its requester. A deleted agent, a revoked credential or
// a revoked token invalidates the ticket (requester_gone); statements
// narrowed since the request invalidate it too (requester_narrowed);
// nothing runs, the job is rejected and the audit says why. When nothing
// changed, or only the session expired, the ticket runs.
func TestApprovalJudgesTheRequesterAsItIsNow(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.admin()
	if j := admin.submit("POST", "/units", unitYAML(t, "svc", false, ""), nil); j["state"] != "succeeded" {
		t.Fatalf("create %v", j)
	}
	const unit = "/units/local/process/svc"
	running := func() {
		t.Helper()
		if st := admin.do("GET", unit, nil, nil); st.body["status"].(map[string]any)["phase"] != "running" {
			admin.submit("POST", unit+"/actions/start", nil, nil)
		}
		admin.waitUnit(unit, func(s map[string]any) bool { return s["phase"] == "running" })
	}
	stmts := func(stop bool) []any {
		out := []any{map[string]any{"permissions": []string{"units:read", "jobs:read"}, "resources": map[string]any{"all": true}, "effect": "allow"}}
		if stop {
			out = append(out, map[string]any{"permissions": []string{"units:stop"}, "resources": map[string]any{"all": true}, "effect": "require_approval"})
		}
		return out
	}
	agent := func(name string) *client {
		t.Helper()
		secret, _ := e.createAgent(admin, map[string]any{"name": name, "statements": stmts(true)})
		ses, _ := session(t, e.client(secret), nil)
		return ses
	}
	// ask files a stop for approval and returns the job and ticket ids.
	ask := func(c *client) (string, string) {
		t.Helper()
		running()
		r := c.do("POST", unit+"/actions/stop", map[string]any{"reason": "SPEC-0014"}, nil)
		if r.status != http.StatusAccepted || r.body["state"] != "pending_approval" {
			t.Fatalf("stop: %d %s", r.status, r.raw)
		}
		return r.body["id"].(string), r.body["approval_id"].(string)
	}
	refused := func(what, job, apr, code string) {
		t.Helper()
		r := admin.do("POST", "/approvals/"+apr+"/approve", map[string]any{"comment": "ok"}, nil)
		if r.status != http.StatusConflict || reasonCode(r) != code {
			t.Fatalf("%s: approve %d %s", what, r.status, r.raw)
		}
		a := admin.do("GET", "/approvals/"+apr, nil, nil).body["approval"].(map[string]any)
		if a["state"] != "invalidated" || a["result_code"] != code {
			t.Fatalf("%s: ticket %v", what, a)
		}
		if j := admin.waitJob(job); j["state"] != "rejected" || !strings.Contains(j["error"].(map[string]any)["details"].(map[string]any)["reason_code"].(string), code) {
			t.Fatalf("%s: job %v", what, j)
		}
		if st := admin.do("GET", unit, nil, nil); st.body["status"].(map[string]any)["phase"] != "running" {
			t.Fatalf("%s: the stop ran", what)
		}
		audit := admin.do("GET", "/audit?limit=200", nil, nil)
		if !strings.Contains(string(audit.raw), job) || !strings.Contains(string(audit.raw), `"`+strings.TrimPrefix(code, "approval_")+`"`) {
			t.Fatalf("%s: audit %s", what, audit.raw)
		}
	}
	approved := func(what, job, apr string) {
		t.Helper()
		if r := admin.do("POST", "/approvals/"+apr+"/approve", map[string]any{"comment": "ok"}, nil); r.status != 200 {
			t.Fatalf("%s: approve %d %s", what, r.status, r.raw)
		}
		if j := admin.waitJob(job); j["state"] != "succeeded" {
			t.Fatalf("%s: job %v", what, j)
		}
		admin.waitUnit(unit, func(s map[string]any) bool { return s["phase"] == "stopped" })
	}

	// Unchanged: the ticket runs.
	ses := agent("a1")
	job, apr := ask(ses)
	approved("unchanged", job, apr)

	// The session expired in the meantime: still the same requester.
	secret, _ := e.createAgent(admin, map[string]any{"name": "a2", "statements": stmts(true)})
	short, _ := session(t, e.client(secret), map[string]any{"ttl": "1s"})
	job, apr = ask(short)
	time.Sleep(1100 * time.Millisecond)
	if r := short.do("GET", "/units", nil, nil); r.status != 401 {
		t.Fatalf("session did not expire: %d", r.status)
	}
	approved("session expired", job, apr)

	// The agent was deleted.
	job, apr = ask(ses)
	if r := admin.do("DELETE", "/agents/a1", nil, nil); r.status != 204 {
		t.Fatalf("delete agent %d", r.status)
	}
	refused("deleted agent", job, apr, core.ReasonRequesterGone)

	// The agent's credential was revoked (its sessions end with it).
	ses = agent("a3")
	job, apr = ask(ses)
	if r := admin.do("DELETE", "/agents/a3/credential", nil, nil); r.status != 204 {
		t.Fatalf("revoke %d", r.status)
	}
	refused("revoked credential", job, apr, core.ReasonRequesterGone)

	// The agent's statements were narrowed: no units:stop any more.
	ses = agent("a4")
	job, apr = ask(ses)
	if r := admin.do("PUT", "/agents/a4", map[string]any{"statements": stmts(false)}, nil); r.status != 200 {
		t.Fatalf("narrow %d %s", r.status, r.raw)
	}
	refused("narrowed agent", job, apr, core.ReasonRequesterNarrowed)

	// Narrowed to other units: the scope no longer covers the target.
	ses = agent("a5")
	job, apr = ask(ses)
	other := append(stmts(false), map[string]any{"permissions": []string{"units:stop"}, "resources": map[string]any{"units": []string{"local/process/other"}}, "effect": "require_approval"})
	if r := admin.do("PUT", "/agents/a5", map[string]any{"statements": other}, nil); r.status != 200 {
		t.Fatalf("narrow scope %d %s", r.status, r.raw)
	}
	refused("narrowed scope", job, apr, core.ReasonRequesterNarrowed)

	// A revoked token.
	tok, tokSecret, err := e.app.Auth.CreateToken(context.Background(), auth.TokenRequest{Name: "t", Statements: []core.Statement{
		{Permissions: []core.Permission{core.PermUnitsRead, core.PermJobsRead}, Resources: allRes, Effect: core.EffectAllow},
		{Permissions: []core.Permission{core.PermUnitsStop}, Resources: allRes, Effect: core.EffectRequireApproval}}})
	if err != nil {
		t.Fatal(err)
	}
	job, apr = ask(e.client(tokSecret))
	if err := e.app.Auth.RevokeToken(context.Background(), tok.ID); err != nil {
		t.Fatal(err)
	}
	refused("revoked token", job, apr, core.ReasonRequesterGone)
}
