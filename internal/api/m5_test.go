package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/auth"
	"github.com/Aimang2002/operations/internal/core"
)

func (e *env) tokenWith(stmts ...core.Statement) *client {
	e.t.Helper()
	_, secret, err := e.app.Auth.CreateToken(context.Background(), auth.TokenRequest{Name: "m5", Statements: stmts})
	if err != nil {
		e.t.Fatal(err)
	}
	return e.client(secret)
}

func (e *env) admin() *client {
	c := e.client("")
	if r := c.login("admin", adminPassword); r.status != 200 {
		e.t.Fatalf("login %d", r.status)
	}
	return c
}

func reasonCode(r resp) string {
	if e, ok := r.body["error"].(map[string]any); ok {
		if d, ok := e["details"].(map[string]any); ok {
			s, _ := d["reason_code"].(string)
			return s
		}
	}
	return ""
}

var allRes = core.Resources{All: true}

// TestApprovalFlowOverHTTP is the A2 acceptance at the API: a stop a
// require_approval statement covers waits as pending_approval with a
// ticket; tokens cannot decide (403 forbidden_zone); a person approves and
// the unit stops; a second ticket is rejected and nothing happens.
func TestApprovalFlowOverHTTP(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.admin()
	if j := admin.submit("POST", "/units", unitYAML(t, "svc", true, ""), nil); j["state"] != "succeeded" {
		t.Fatalf("create %v", j)
	}
	admin.submit("POST", "/units/local/process/svc/actions/start", nil, nil)
	admin.waitUnit("/units/local/process/svc", func(s map[string]any) bool { return s["phase"] == "running" })
	ai := e.tokenWith(
		core.Statement{Permissions: []core.Permission{core.PermUnitsRead, core.PermJobsRead}, Resources: allRes, Effect: core.EffectAllow},
		core.Statement{Permissions: []core.Permission{core.PermUnitsStop}, Resources: allRes, Effect: core.EffectRequireApproval})
	r := ai.do("POST", "/units/local/process/svc/actions/stop", map[string]any{"reason": "it misbehaves"}, nil)
	if r.status != http.StatusAccepted || r.body["state"] != "pending_approval" || r.body["approval_id"] == nil {
		t.Fatalf("stop: %d %s", r.status, r.raw)
	}
	jobID, aprID := r.body["id"].(string), r.body["approval_id"].(string)
	list := admin.do("GET", "/approvals?state=pending", nil, nil)
	if list.status != 200 || list.body["counts"].(map[string]any)["pending"] != float64(1) || !strings.Contains(string(list.raw), aprID) {
		t.Fatalf("list %d %s", list.status, list.raw)
	}
	det := ai.do("GET", "/approvals/"+aprID, nil, nil)
	if det.status != 200 || det.body["approval"].(map[string]any)["plan_hash"] == "" || det.body["job"] == nil {
		t.Fatalf("detail %d %s", det.status, det.raw)
	}
	for _, path := range []string{"/approvals/" + aprID + "/approve", "/approvals/" + aprID + "/reject"} {
		if r := ai.do("POST", path, map[string]any{"comment": "self"}, nil); r.status != 403 || r.code() != "forbidden_zone" {
			t.Fatalf("token %s: %d %s", path, r.status, r.raw)
		}
	}
	// Even an admin-template token cannot decide.
	full := e.tokenWith(core.TemplateStatements(core.TemplateAdmin)...)
	if r := full.do("POST", "/approvals/"+aprID+"/approve", nil, nil); r.status != 403 || r.code() != "forbidden_zone" {
		t.Fatalf("admin token approve: %d %s", r.status, r.raw)
	}
	if r := admin.do("POST", "/approvals/"+aprID+"/approve", map[string]any{"comment": "ok"}, nil); r.status != 200 {
		t.Fatalf("approve %d %s", r.status, r.raw)
	}
	if j := admin.waitJob(jobID); j["state"] != "succeeded" {
		t.Fatalf("job %v", j)
	}
	admin.waitUnit("/units/local/process/svc", func(s map[string]any) bool { return s["phase"] == "stopped" })
	// A second request is rejected with a reason; the requester sees why.
	admin.submit("POST", "/units/local/process/svc/actions/start", nil, nil)
	admin.waitUnit("/units/local/process/svc", func(s map[string]any) bool { return s["phase"] == "running" })
	r = ai.do("POST", "/units/local/process/svc/actions/stop", nil, nil)
	jobID, aprID = r.body["id"].(string), r.body["approval_id"].(string)
	if r := admin.do("POST", "/approvals/"+aprID+"/reject", map[string]any{}, nil); r.status != 400 {
		t.Fatalf("reject without a reason: %d %s", r.status, r.raw)
	}
	if r := admin.do("POST", "/approvals/"+aprID+"/reject", map[string]any{"comment": "not now"}, nil); r.status != 200 ||
		r.body["approval"].(map[string]any)["state"] != "rejected" {
		t.Fatalf("reject %d %s", r.status, r.raw)
	}
	j := ai.do("GET", "/jobs/"+jobID, nil, nil)
	if j.body["state"] != "rejected" || !strings.Contains(string(j.raw), "approval_rejected") {
		t.Fatalf("rejected job %s", j.raw)
	}
	if st := admin.do("GET", "/units/local/process/svc", nil, nil); st.body["status"].(map[string]any)["phase"] != "running" {
		t.Fatalf("a rejected stop ran")
	}
	// The audit records who approved and who rejected.
	audit := admin.do("GET", "/audit?limit=200", nil, nil)
	if !strings.Contains(string(audit.raw), `"approvals.approve"`) || !strings.Contains(string(audit.raw), `"approvals.reject"`) ||
		!strings.Contains(string(audit.raw), "not now") {
		t.Fatalf("audit %s", audit.raw)
	}
	// A require_approval statement on an operation that is not a job is
	// refused: there is nothing to approve.
	grp := e.tokenWith(core.Statement{Permissions: []core.Permission{core.PermGroupsWrite}, Resources: allRes, Effect: core.EffectRequireApproval})
	if r := grp.do("PUT", "/groups/g", map[string]any{"metadata": map[string]any{"title": "x"}}, nil); r.status != 403 || reasonCode(r) != core.ReasonApprovalNotSupported {
		t.Fatalf("groups put: %d %s", r.status, r.raw)
	}
}

// TestAutomationSwitchOverHTTP: an AI may pause, never resume; while
// paused its changes are refused (automation_paused) and a person's are
// not; /auth/me says so.
func TestAutomationSwitchOverHTTP(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.admin()
	if j := admin.submit("POST", "/units", unitYAML(t, "svc", false, ""), nil); j["state"] != "succeeded" {
		t.Fatalf("create %v", j)
	}
	ai := e.tokenWith(core.Statement{Permissions: []core.Permission{core.PermUnitsRead, core.PermJobsRead, core.PermUnitsControl, core.PermAutomationPause},
		Resources: allRes, Effect: core.EffectAllow})
	if r := ai.do("GET", "/automation", nil, nil); r.status != 200 || r.body["paused"] != false {
		t.Fatalf("get %d %s", r.status, r.raw)
	}
	if r := ai.do("POST", "/automation/pause", map[string]any{"reason": "something is off"}, nil); r.status != 200 || r.body["paused"] != true || r.body["applies_to_me"] != true {
		t.Fatalf("pause %d %s", r.status, r.raw)
	}
	r := ai.do("POST", "/units/local/process/svc/actions/start", nil, nil)
	if r.status != 403 || r.code() != "policy_denied" || reasonCode(r) != core.ReasonAutomationPaused {
		t.Fatalf("start while paused: %d %s", r.status, r.raw)
	}
	if me := ai.do("GET", "/auth/me", nil, nil); me.body["effective_permissions"].(map[string]any)["automation_paused"] != true {
		t.Fatalf("me %s", me.raw)
	}
	if r := ai.do("POST", "/automation/resume", nil, nil); r.status != 403 || r.code() != "forbidden_zone" {
		t.Fatalf("token resume %d %s", r.status, r.raw)
	}
	if j := admin.submit("POST", "/units/local/process/svc/actions/start", nil, nil); j["state"] != "succeeded" {
		t.Fatalf("a person's start while paused: %v", j)
	}
	if r := admin.do("POST", "/automation/resume", nil, nil); r.status != 200 || r.body["paused"] != false {
		t.Fatalf("resume %d %s", r.status, r.raw)
	}
	r = ai.do("POST", "/units/local/process/svc/actions/restart", nil, nil)
	if r.status != http.StatusAccepted {
		t.Fatalf("restart after resume: %d %s", r.status, r.raw)
	}
	admin.waitJob(r.body["id"].(string))
	// The switch is persisted.
	if v, ok, err := e.app.State.GetSetting(context.Background(), "automation"); err != nil || !ok || !strings.Contains(v, `"paused":false`) {
		t.Fatalf("setting %q %v %v", v, ok, err)
	}
}

// TestExplainMatchesExecution: /policy/explain decides as the job does,
// for the same principal and request; budgets show in /auth/me.
func TestExplainMatchesExecution(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.admin()
	for _, n := range []string{"a", "b"} {
		if j := admin.submit("POST", "/units", unitYAML(t, n, false, ""), nil); j["state"] != "succeeded" {
			t.Fatalf("create %v", j)
		}
	}
	ai := e.tokenWith(
		core.Statement{Permissions: []core.Permission{core.PermUnitsRead, core.PermJobsRead}, Resources: allRes, Effect: core.EffectAllow},
		core.Statement{Permissions: []core.Permission{core.PermUnitsControl}, Resources: allRes, Effect: core.EffectAllow,
			Conditions: &core.Conditions{MaxPerHour: 1, CooldownPerUnit: core.Duration(time.Hour)}},
		core.Statement{Permissions: []core.Permission{core.PermUnitsStop}, Resources: core.Resources{Units: []string{"local/process/a"}}, Effect: core.EffectRequireApproval},
		core.Statement{Permissions: []core.Permission{core.PermUnitsDelete}, Resources: allRes, Effect: core.EffectDeny})
	type tc struct {
		action, unit string
		path         string
	}
	cases := []tc{
		{"unit.start", "local/process/a", "/units/local/process/a/actions/start"},
		{"unit.start", "local/process/b", "/units/local/process/b/actions/start"},     // budget used up by the first
		{"unit.stop", "local/process/a", "/units/local/process/a/actions/stop"},       // needs approval
		{"unit.stop", "local/process/b", "/units/local/process/b/actions/stop"},       // not covered
		{"unit.restart", "local/process/a", "/units/local/process/a/actions/restart"}, // budget, cooldown
	}
	for _, c := range cases {
		x := ai.do("POST", "/policy/explain", map[string]any{"action": c.action, "targets": []string{c.unit}}, nil)
		if x.status != 200 {
			t.Fatalf("explain %d %s", x.status, x.raw)
		}
		xd := x.body["decision"].(map[string]any)
		r := ai.do("POST", c.path, nil, nil)
		var effect, code string
		switch {
		case r.status == http.StatusAccepted && r.body["state"] == "pending_approval":
			effect = "require_approval"
		case r.status == http.StatusAccepted:
			effect = "allow"
			admin.waitJob(r.body["id"].(string))
		default:
			effect, code = "deny", reasonCode(r)
		}
		xcode, _ := xd["reason_code"].(string)
		if xd["effect"] != effect || xcode != code {
			t.Fatalf("%s %s: explain %v/%q, execution %s/%q (%s)", c.action, c.unit, xd["effect"], xcode, effect, code, r.raw)
		}
	}
	me := ai.do("GET", "/auth/me", nil, nil)
	if !strings.Contains(string(me.raw), `"usage":[{"index":1,"max_per_hour":1,"used":1,"remaining":0`) {
		t.Fatalf("me usage %s", me.raw)
	}
	// Only a user may explain someone else's decisions.
	other := map[string]any{"principal": map[string]any{"kind": "user", "id": "x"}, "permission": "units:read"}
	if r := ai.do("POST", "/policy/explain", other, nil); r.status != 403 {
		t.Fatalf("token explaining another principal %d", r.status)
	}
	// Explaining writes no audit.
	before := len(admin.do("GET", "/audit?limit=200", nil, nil).body["items"].([]any))
	ai.do("POST", "/policy/explain", map[string]any{"permission": "units:read"}, nil)
	if after := len(admin.do("GET", "/audit?limit=200", nil, nil).body["items"].([]any)); after != before {
		t.Fatalf("explain wrote audit: %d -> %d", before, after)
	}
}

// TestRunbooksOverHTTP (A6): the runbooks are listed off by default; a
// person (or a token with alerts:rules) turns one on; an AI 运维 agent
// cannot.
func TestRunbooksOverHTTP(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.admin()
	r := admin.do("GET", "/runbooks", nil, nil)
	items, _ := r.body["items"].([]any)
	if r.status != 200 || len(items) == 0 {
		t.Fatalf("list %d %s", r.status, r.raw)
	}
	for _, it := range items {
		if it.(map[string]any)["enabled"] != false {
			t.Fatalf("a runbook is on by default: %s", r.raw)
		}
	}
	secret, _ := e.createAgent(admin, map[string]any{"name": "ops-ai", "template": "ai_ops"})
	ses, _ := session(t, e.client(secret), nil)
	if r := ses.do("PUT", "/runbooks/restart-once", map[string]any{"enabled": true}, nil); r.status != 403 {
		t.Fatalf("agent toggling a runbook: %d %s", r.status, r.raw)
	}
	if r := admin.do("PUT", "/runbooks/restart-once", map[string]any{"enabled": true}, nil); r.status != 200 || r.body["enabled"] != true {
		t.Fatalf("enable %d %s", r.status, r.raw)
	}
	if r := admin.do("PUT", "/runbooks/nope", map[string]any{"enabled": true}, nil); r.status != 404 {
		t.Fatalf("unknown %d", r.status)
	}
}
