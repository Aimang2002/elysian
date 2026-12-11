package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Aimang2002/elysian/internal/core"
)

// TestCombinedRequestsNeedEveryPart (SPEC-0014 2.3): a request that does
// two things needs the permission of each part on its own. Start with
// enable_boot needs what enable needs (units:stop); saving a definition
// with restart=true needs what restart needs (units:control). A part
// that requires approval makes the whole request wait for it.
func TestCombinedRequestsNeedEveryPart(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.admin()
	if j := admin.submit("POST", "/units", unitYAML(t, "svc", false, ""), nil); j["state"] != "succeeded" {
		t.Fatalf("create %v", j)
	}
	const unit = "/units/local/process/svc"
	read := core.Statement{Permissions: []core.Permission{core.PermUnitsRead, core.PermJobsRead}, Resources: allRes, Effect: core.EffectAllow}
	allow := func(perms ...core.Permission) core.Statement {
		return core.Statement{Permissions: perms, Resources: allRes, Effect: core.EffectAllow}
	}
	denied := func(what string, r resp, perm core.Permission) {
		t.Helper()
		if r.status != http.StatusForbidden || r.code() != "policy_denied" || !strings.Contains(string(r.raw), string(perm)) {
			t.Fatalf("%s: %d %s", what, r.status, r.raw)
		}
	}
	enabled := func() bool {
		t.Helper()
		r := admin.do("GET", unit, nil, nil)
		return r.body["unit"].(map[string]any)["spec"].(map[string]any)["enabled"] == true
	}
	stop := func() {
		t.Helper()
		admin.submit("POST", unit+"/actions/stop", map[string]any{"disable_boot": true}, nil)
		admin.waitUnit(unit, func(s map[string]any) bool { return s["phase"] == "stopped" })
	}

	// start + enable_boot: units:control alone is not enough.
	ctl := e.tokenWith(read, allow(core.PermUnitsControl))
	denied("start+enable_boot with units:control", ctl.do("POST", unit+"/actions/start", map[string]any{"reason": "t", "enable_boot": true}, nil), core.PermUnitsStop)
	if enabled() {
		t.Fatal("a refused enable_boot changed spec.enabled")
	}
	if j := ctl.submit("POST", unit+"/actions/start", map[string]any{"reason": "t"}, nil); j["state"] != "succeeded" {
		t.Fatalf("start alone %v", j)
	}
	stop()
	both := e.tokenWith(read, allow(core.PermUnitsControl, core.PermUnitsStop))
	if j := both.submit("POST", unit+"/actions/start", map[string]any{"reason": "t", "enable_boot": true}, nil); j["state"] != "succeeded" || !enabled() {
		t.Fatalf("start+enable_boot with both %v", j)
	}
	stop()

	// PUT + restart=true: units:edit alone is not enough.
	body := unitYAML(t, "svc", false, "")
	edit := e.tokenWith(read, allow(core.PermUnitsEdit))
	denied("put+restart with units:edit", edit.do("PUT", unit+"?restart=true&reason=t", body, nil), core.PermUnitsControl)
	if j := edit.submit("PUT", unit+"?reason=t", body, nil); j["state"] != "succeeded" {
		t.Fatalf("put alone %v", j)
	}
	editCtl := e.tokenWith(read, allow(core.PermUnitsEdit, core.PermUnitsControl))
	if j := editCtl.submit("PUT", unit+"?restart=true&reason=t", body, nil); j["state"] != "succeeded" {
		t.Fatalf("put+restart with both %v", j)
	}
	// An explicit deny of the further permission refuses too.
	deny := core.Statement{Permissions: []core.Permission{core.PermUnitsControl}, Resources: allRes, Effect: core.EffectDeny}
	editAll := e.tokenWith(read, allow(core.PermUnitsEdit, core.PermUnitsControl), deny)
	denied("put+restart with units:control denied", editAll.do("PUT", unit+"?restart=true&reason=t", body, nil), core.PermUnitsControl)

	// A further permission that requires approval makes the request wait.
	ask := e.tokenWith(read, allow(core.PermUnitsControl),
		core.Statement{Permissions: []core.Permission{core.PermUnitsStop}, Resources: allRes, Effect: core.EffectRequireApproval})
	r := ask.do("POST", unit+"/actions/start", map[string]any{"reason": "t", "enable_boot": true}, nil)
	if r.status != http.StatusAccepted || r.body["state"] != "pending_approval" {
		t.Fatalf("start+enable_boot needing approval: %d %s", r.status, r.raw)
	}
	if a := admin.do("POST", "/approvals/"+r.body["approval_id"].(string)+"/approve", map[string]any{"comment": "ok"}, nil); a.status != 200 {
		t.Fatalf("approve %d %s", a.status, a.raw)
	}
	if j := admin.waitJob(r.body["id"].(string)); j["state"] != "succeeded" || !enabled() {
		t.Fatalf("approved start+enable_boot %v", j)
	}
}
