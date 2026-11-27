package api_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/auth"
	"github.com/Aimang2002/operations/internal/config"
	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/provider/systemd/systemdtest"
)

// accessEnv runs the API against the fake systemd with one access path user
// unit (frpc.service) at the given level. The fake also provides the
// recorded systemctl/systemd-run the automatic restore uses.
func accessEnv(t *testing.T, level core.AccessPathLevel) (*env, *systemdtest.Fake, *client) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	f := systemdtest.StartIn(t, filepath.Join(home, ".config", "systemd", "user"))
	f.User.Add(systemdtest.Unit{Name: "frpc.service", ActiveState: "active", UnitFileState: "enabled",
		FragmentPath: f.UnitFile("frpc.service"), ExecStart: []string{"/usr/local/bin/frpc", "-c", "frpc.toml"}})
	e := newEnv(t, func(c *config.Config) {
		c.Policy.AccessPath = string(level)
		c.Providers = map[string]config.ProviderConfig{
			"docker": {Socket: filepath.Join(c.Home, "no-docker.sock")},
			"systemd": {UserBus: f.User.Address(), SystemBus: f.System.Address(), Journalctl: f.Journalctl(),
				CgroupRoot: f.CgroupDir(), Timeout: core.Duration(2 * time.Second),
				Systemctl: f.Systemctl(), SystemdRun: f.SystemdRun()},
		}
	})
	admin := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	// Only an admin session (or the local channel) may mark the access
	// path, so the unit is created from a browser session.
	session := e.client("")
	session.login("admin", adminPassword)
	spec := "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: frpc}\nspec:\n  provider: systemd\n  enabled: true\n  access_path: true\n  systemd: {scope: user, unit: frpc.service}\n"
	if j := session.submit("POST", "/units", spec, nil); j["state"] != "succeeded" {
		t.Fatalf("adopt: %v", j)
	}
	admin.waitUnit("/units/local/systemd/frpc", func(s map[string]any) bool { return s["phase"] == "running" })
	return e, f, admin
}

// closeToken holds every permission a token may hold, including
// access_path:close.
func closeToken(t *testing.T, e *env) *client {
	t.Helper()
	perms, _ := core.TemplatePermissions(core.TemplateAdmin)
	_, secret, err := e.app.Auth.CreateToken(t.Context(), auth.TokenRequest{Name: "closer", Statements: []core.Statement{
		{Permissions: perms, Resources: core.Resources{All: true}, Effect: core.EffectAllow}}})
	if err != nil {
		t.Fatal(err)
	}
	return e.client(secret)
}

// TestNoAPIModifiesAccessPathLevel: ADR-0013 forbids any API that changes
// the level. The level comes from the configuration file only: no route
// names it, and a unit document cannot carry it as a spec field.
func TestNoAPIModifiesAccessPathLevel(t *testing.T) {
	e, _, admin := accessEnv(t, core.AccessPathLocked)
	for _, rt := range e.app.API.Routes() {
		if strings.Contains(strings.ToLower(rt.Path), "access_path") || strings.Contains(strings.ToLower(rt.Path), "access-path") {
			t.Errorf("route %s %s looks like it changes the access path level", rt.Method, rt.Path)
		}
	}
	// A spec field named policy is an unknown field of the unit schema, and
	// it never reaches the instance policy.
	bad := "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: frpc}\nspec:\n  provider: systemd\n  enabled: true\n  access_path: true\n  policy: {access_path: off}\n  systemd: {scope: user, unit: frpc.service}\n"
	r := admin.do("PUT", "/units/local/systemd/frpc", bad, nil)
	if r.status != http.StatusUnprocessableEntity || !strings.Contains(string(r.raw), "unknown_field") {
		t.Fatalf("a spec field named policy was accepted: %d %s", r.status, r.raw)
	}
	// The level in effect is still the configuration's.
	if e.app.AccessPathLevel != core.AccessPathLocked {
		t.Fatalf("level changed to %s", e.app.AccessPathLevel)
	}
}

// TestAccessPathLocked: at locked every principal gets access_path_locked
// for each closing action, restarting works, the unit view says so, and a
// dry run gives the same answer.
func TestAccessPathLocked(t *testing.T) {
	e, f, admin := accessEnv(t, core.AccessPathLocked)
	sess := e.client("")
	sess.login("admin", adminPassword)
	for name, c := range map[string]*client{"admin token": admin, "admin session": sess, "token with access_path:close": closeToken(t, e)} {
		for _, path := range []string{"/units/local/systemd/frpc/actions/stop", "/units/local/systemd/frpc/actions/disable"} {
			r := c.do("POST", path, map[string]any{"confirm": "frpc"}, nil)
			if r.status != http.StatusForbidden || r.code() != "forbidden" || !strings.Contains(string(r.raw), core.ReasonAccessPathLocked) {
				t.Errorf("%s %s: %d %s", name, path, r.status, r.raw)
			}
		}
		if r := c.do("DELETE", "/units/local/systemd/frpc?confirm=frpc", nil, nil); r.status != http.StatusForbidden || !strings.Contains(string(r.raw), core.ReasonAccessPathLocked) {
			t.Errorf("%s delete: %d %s", name, r.status, r.raw)
		}
		// The dry run gives the same answer as the execution.
		r := c.do("POST", "/units/local/systemd/frpc/actions/stop", map[string]any{"dry_run": true, "confirm": "frpc"}, nil)
		if r.status == http.StatusAccepted {
			t.Errorf("%s dry run stop accepted: %s", name, r.raw)
		}
	}
	// Dropping access_path is a close too: locked refuses it, and the unit
	// keeps the attribute.
	drop := "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: frpc}\nspec:\n  provider: systemd\n  enabled: true\n  access_path: false\n  systemd: {scope: user, unit: frpc.service}\n"
	if r := sess.do("PUT", "/units/local/systemd/frpc", drop, nil); r.status != http.StatusForbidden || !strings.Contains(string(r.raw), core.ReasonAccessPathLocked) {
		t.Fatalf("dropping access_path at locked: %d %s", r.status, r.raw)
	}
	// The unit view tells the interface that no close action is available.
	v := admin.do("GET", "/units/local/systemd/frpc", nil, nil)
	access, _ := v.body["access"].(map[string]any)
	if access == nil || access["level"] != "locked" || access["closable"] != false || access["close_blocked_reason"] != core.ReasonAccessPathLocked {
		t.Fatalf("access info: %s", v.raw)
	}
	// Restarting is allowed at locked.
	rs := admin.do("POST", "/units/local/systemd/frpc/actions/restart", map[string]any{"reason": "watchdog", "confirm": "frpc"}, nil)
	if rs.status != http.StatusAccepted {
		t.Fatalf("restart: %d %s", rs.status, rs.raw)
	}
	if j := admin.waitJob(rs.body["id"].(string)); j["state"] != "succeeded" {
		t.Fatalf("restart job: %v", j)
	}
	// The access path restart is the atomic stop + start of the watchdog,
	// not the provider's own RestartUnit (ADR-0013 section 3).
	if f.User.CountCalls("org.freedesktop.systemd1.Manager.StopUnit") == 0 ||
		f.User.CountCalls("org.freedesktop.systemd1.Manager.StartUnit") == 0 {
		t.Fatalf("watchdog calls: %v", f.User.Calls())
	}
	// /auth/me carries the level for this principal.
	me := closeToken(t, e).do("GET", "/auth/me", nil, nil)
	ep := me.body["effective_permissions"].(map[string]any)
	if ep["access_path_level"] != "locked" {
		t.Fatalf("me: %s", me.raw)
	}
}

// TestAccessPathConfirm: at confirm an admin session may close after typing
// the name, a token needs access_path:close, and "off" leaves the ordinary
// rules.
func TestAccessPathConfirm(t *testing.T) {
	e, _, admin := accessEnv(t, core.AccessPathConfirm)
	// The admin template holds every permission a token may hold, including
	// access_path:close; the token that may not close is the template minus
	// that one permission.
	perms, _ := core.TemplatePermissions(core.TemplateAdmin)
	var noClose []core.Permission
	for _, p := range perms {
		if p != core.PermAccessPathClose {
			noClose = append(noClose, p)
		}
	}
	_, secret, err := e.app.Auth.CreateToken(t.Context(), auth.TokenRequest{Name: "no-close", Statements: []core.Statement{
		{Permissions: noClose, Resources: core.Resources{All: true}, Effect: core.EffectAllow}}})
	if err != nil {
		t.Fatal(err)
	}
	plain := e.client(secret)
	if r := plain.do("POST", "/units/local/systemd/frpc/actions/stop", map[string]any{"confirm": "frpc"}, nil); r.status != http.StatusForbidden || !strings.Contains(string(r.raw), core.ReasonAccessPathNeedsPermission) {
		t.Fatalf("token without access_path:close: %d %s", r.status, r.raw)
	}
	if r := closeToken(t, e).do("POST", "/units/local/systemd/frpc/actions/stop", map[string]any{"confirm": "frpc"}, nil); r.status != http.StatusAccepted {
		t.Fatalf("token with access_path:close: %d %s", r.status, r.raw)
	} else {
		admin.waitJob(r.body["id"].(string))
	}
	// Stop always needs the name typed, like any protected unit.
	if r := admin.do("POST", "/units/local/systemd/frpc/actions/stop", nil, nil); r.status != http.StatusPreconditionRequired {
		t.Fatalf("stop without confirm: %d %s", r.status, r.raw)
	}
}

// TestAccessPathOff: off leaves the access path to the ordinary rules, so a
// token with units:stop may stop it after typing the name.
func TestAccessPathOff(t *testing.T) {
	e, _, admin := accessEnv(t, core.AccessPathOff)
	plain := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	if r := plain.do("POST", "/units/local/systemd/frpc/actions/stop", map[string]any{"confirm": "frpc"}, nil); r.status != http.StatusAccepted {
		t.Fatalf("off stop: %d %s", r.status, r.raw)
	}
	_ = e
	_ = admin
}

// TestAccessPathBatchSkips: batch and group operations leave access path
// units alone and say why.
func TestAccessPathBatchSkips(t *testing.T) {
	_, f, admin := accessEnv(t, core.AccessPathConfirm)
	f.User.Add(systemdtest.Unit{Name: "worker.service", ActiveState: "active", UnitFileState: "enabled",
		FragmentPath: f.UnitFile("worker.service")})
	spec := "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: worker}\nspec:\n  provider: systemd\n  enabled: true\n  systemd: {scope: user, unit: worker.service}\n"
	if j := admin.submit("POST", "/units", spec, nil); j["state"] != "succeeded" {
		t.Fatalf("worker: %v", j)
	}
	admin.waitUnit("/units/local/systemd/worker", func(s map[string]any) bool { return s["phase"] == "running" })
	r := admin.do("POST", "/actions/batch", map[string]any{"action": "restart", "targets": map[string]any{"ids": []string{"local/systemd/worker", "local/systemd/frpc"}}}, nil)
	if r.status != http.StatusAccepted {
		t.Fatalf("batch: %d %s", r.status, r.raw)
	}
	j := admin.waitJob(r.body["id"].(string))
	steps, _ := j["steps"].([]any)
	found := false
	for _, raw := range steps {
		s := raw.(map[string]any)
		if s["unit"] == "local/systemd/frpc" {
			if s["state"] != "skipped" || s["skip_code"] != core.SkipAccessPath {
				t.Fatalf("frpc step: %v", s)
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("no frpc step in %v", j["steps"])
	}
	// A whole group (整组) skips it too, with the same reason.
	r = admin.do("POST", "/actions/batch", map[string]any{"action": "stop", "targets": map[string]any{"ids": []string{"local/systemd/worker", "local/systemd/frpc"}}, "confirm": "worker"}, nil)
	if r.status != http.StatusAccepted {
		t.Fatalf("group stop: %d %s", r.status, r.raw)
	}
	j = admin.waitJob(r.body["id"].(string))
	for _, raw := range j["steps"].([]any) {
		s := raw.(map[string]any)
		if s["unit"] == "local/systemd/frpc" && (s["state"] != "skipped" || s["skip_code"] != core.SkipAccessPath) {
			t.Fatalf("group stop frpc step: %v", s)
		}
	}
}

// TestAccessPathRestoreSchedules: stopping at confirm with restore_in records
// the transient timer, and a manual start cancels it.
func TestAccessPathRestoreSchedules(t *testing.T) {
	_, f, admin := accessEnv(t, core.AccessPathConfirm)
	r := admin.do("POST", "/units/local/systemd/frpc/actions/stop", map[string]any{"confirm": "frpc", "restore_in": "10m"}, nil)
	if r.status != http.StatusAccepted {
		t.Fatalf("stop: %d %s", r.status, r.raw)
	}
	j := admin.waitJob(r.body["id"].(string))
	if j["state"] != "succeeded" {
		t.Fatalf("stop job: %v", j)
	}
	restore, _ := j["restore"].(map[string]any)
	if restore == nil || restore["timer"] != "ops-restore-frpc" {
		t.Fatalf("job restore: %v", j["restore"])
	}
	timers := f.RestoreTimers()
	if len(timers) != 1 || timers[0].Name != "ops-restore-frpc" || timers[0].Unit != "frpc.service" {
		t.Fatalf("timers %v (calls %v)", timers, f.RestoreCalls())
	}
	// The timer fires on its own: the fake's systemd starts the unit with
	// no panel involved (ADR-0013 section 4).
	if err := f.FireRestore(timers[0]); err != nil {
		t.Fatal(err)
	}
	if u, ok := f.User.Get("frpc.service"); !ok || u.ActiveState != "active" {
		t.Fatalf("after the timer fired: %+v", u)
	}
	// A manual start cancels the timer.
	if r := admin.do("POST", "/units/local/systemd/frpc/actions/start", nil, nil); r.status != http.StatusAccepted {
		t.Fatalf("start: %d %s", r.status, r.raw)
	}
	if j := admin.waitJob(r.body["id"].(string)); j["state"] != "succeeded" {
		t.Fatalf("start job: %v", j)
	}
	// The cancel is issued from the job's own goroutine; wait for it.
	canceled := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !canceled {
		for _, call := range f.RestoreCalls() {
			if strings.Contains(call, "stop ops-restore-frpc.timer") {
				canceled = true
			}
		}
		if !canceled {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if !canceled {
		t.Fatalf("no cancel call in %v", f.RestoreCalls())
	}
}
