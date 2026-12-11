package api_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/provider/systemd/systemdtest"
)

func TestMain(m *testing.M) {
	// The fake journalctl is this test binary started through a symlink.
	systemdtest.MaybeJournalctl()
	os.Exit(m.Run())
}

// systemdEnv runs the API against the fake systemd (seeded). The fake's
// user units claim to live in the real ~/.config/systemd/user, the
// provider's default unit directory; nothing is written there.
func systemdEnv(t *testing.T) (*env, *systemdtest.Fake, *client) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	f := systemdtest.StartIn(t, filepath.Join(home, ".config", "systemd", "user"))
	f.Seed()
	e := newEnv(t, func(c *config.Config) {
		c.Providers = map[string]config.ProviderConfig{
			"docker": {Socket: filepath.Join(c.Home, "no-docker.sock")},
			"systemd": {UserBus: f.User.Address(), SystemBus: f.System.Address(), Journalctl: f.Journalctl(),
				CgroupRoot: f.CgroupDir(), Timeout: core.Duration(2 * time.Second)},
		}
	})
	return e, f, e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
}

// controlCalls are the manager methods that change something.
func controlCalls(f *systemdtest.Fake) int {
	n := 0
	for _, s := range []*systemdtest.Server{f.User, f.System} {
		for _, c := range s.Calls() {
			for _, m := range []string{"StartUnit", "StopUnit", "RestartUnit", "EnableUnitFiles", "DisableUnitFiles", "Reload"} {
				if strings.HasSuffix(c, "."+m) {
					n++
				}
			}
		}
	}
	return n
}

// TestSystemdAPI covers SPEC-0005 A1 through the API on the fake systemd:
// the board's display, the inbox (only the user's own units, never the
// system's), adopting without touching the unit, control of user units,
// system units the panel's account may not control (no buttons, a
// forced control fails forbidden; SPEC-0015), logs and their
// failure, and validation.
func TestSystemdAPI(t *testing.T) {
	_, f, c := systemdEnv(t)

	// The board comes from /providers.
	var sysd map[string]any
	for _, p := range c.do("GET", "/providers", nil, nil).body["items"].([]any) {
		if m := p.(map[string]any); m["kind"] == "systemd" {
			sysd = m
		}
	}
	d, _ := sysd["display"].(map[string]any)
	if d["code"] != "SYSD" || d["title"] != "系统服务" || d["icon"] != "systemd" || d["order"] != float64(30) ||
		sysd["auto_repair_default"] != false || sysd["discovers"] != true {
		t.Fatalf("provider %v", sysd)
	}
	if tpl := sysd["templates"].([]any); len(tpl) != 1 || tpl[0].(map[string]any)["title"] != "纳管已有 systemd 服务" {
		t.Fatalf("templates %v", tpl)
	}

	// Inbox: the user's own units only.
	r := c.inbox("?provider=systemd", "listing the user units", func(r resp) bool { return has(names(r, "items"), "inbox-notes.service") })
	got := names(r, "items")
	for _, want := range []string{"demo-sysd-web.service", "Inbox-Backup.service", "inbox-tunnel@home.service"} {
		if !has(got, want) {
			t.Errorf("%s not in the inbox: %v", want, got)
		}
	}
	for _, not := range []string{"dbus.service", "gnome-keyring-daemon.service", "inbox-tunnel@.service", "cron.service", "demo-system-nginx.service"} {
		if has(got, not) {
			t.Errorf("%s is in the inbox", not)
		}
	}
	if strings.Contains(string(r.raw), systemdtest.Secret) {
		t.Fatal("the fake secret is in the inbox")
	}

	// Adopting registers the unit, enabled from UnitFileState, and sends
	// nothing that changes systemd.
	before := controlCalls(f)
	j := c.submit("POST", "/discovered/systemd/inbox-notes.service/adopt", map[string]any{"reason": "watch it"}, nil)
	if j["state"] != "succeeded" {
		t.Fatalf("adopt %v", j)
	}
	unit := c.do("GET", "/units/local/systemd/inbox-notes", nil, nil)
	spec := unit.body["unit"].(map[string]any)["spec"].(map[string]any)
	sec, _ := spec["systemd"].(map[string]any)
	if spec["enabled"] != true || sec["scope"] != "user" || sec["unit"] != "inbox-notes.service" {
		t.Fatalf("adopted spec %v", spec)
	}
	st := c.waitUnit("/units/local/systemd/inbox-notes", func(s map[string]any) bool { return s["phase"] == "running" })
	if bs := st["boot_setting"].(map[string]any); bs["kind"] != "unit_file_state" || bs["enabled"] != true || st["boot_mismatch"] == true {
		t.Fatalf("boot setting %v", st)
	}
	time.Sleep(300 * time.Millisecond)
	if n := controlCalls(f) - before; n != 0 {
		t.Fatalf("adopting sent %d control calls", n)
	}
	caps := func(path string) []string {
		var out []string
		for _, x := range c.do("GET", path, nil, nil).body["capabilities"].([]any) {
			out = append(out, x.(string))
		}
		return out
	}
	if cs := caps("/units/local/systemd/inbox-notes"); !slices.Contains(cs, "stop") || !slices.Contains(cs, "set_boot") || !slices.Contains(cs, "logs") {
		t.Fatalf("user unit capabilities %v", cs)
	}

	// Control of a user unit.
	if j := c.submit("POST", "/units/local/systemd/inbox-notes/actions/stop", nil, nil); j["state"] != "succeeded" {
		t.Fatalf("stop %v", j)
	}
	if u, _ := f.User.Get("inbox-notes.service"); u.ActiveState != "inactive" {
		t.Fatalf("after stop %+v", u)
	}
	c.waitUnit("/units/local/systemd/inbox-notes", func(s map[string]any) bool { return s["phase"] == "stopped" && s["sync"] == "held" })

	// A system unit registered by hand: the fake system manager refuses
	// controls and there is no polkit to ask, so none is offered.
	sysYAML := "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: cron}\nspec:\n  provider: systemd\n  enabled: true\n  systemd: {scope: system, unit: cron.service}\n"
	if j := c.submit("POST", "/units", sysYAML, nil); j["state"] != "succeeded" {
		t.Fatalf("create system unit %v", j)
	}
	st = c.waitUnit("/units/local/systemd/cron", func(s map[string]any) bool {
		n, _ := s["capability_notes"].([]any)
		return s["phase"] == "running" && len(n) == 4
	})
	if n := st["capability_notes"].([]any)[0].(map[string]any); n["code"] != "system_scope_not_permitted" || n["params"].(map[string]any)["user"] == "" {
		t.Fatalf("system unit notes %v", st["capability_notes"])
	}
	cs := caps("/units/local/systemd/cron")
	for _, no := range []string{"start", "stop", "restart", "set_boot"} {
		if slices.Contains(cs, no) {
			t.Errorf("system unit has %s: %v", no, cs)
		}
	}
	// Forced anyway: systemd decides, and says no.
	for _, action := range []string{"start", "stop", "restart", "disable"} {
		j := c.submit("POST", "/units/local/systemd/cron/actions/"+action, nil, nil)
		steps, _ := j["steps"].([]any)
		if j["state"] != "failed" || len(steps) != 1 || !strings.Contains(fmt.Sprint(steps[0].(map[string]any)["error"]), "the system does not allow it to "+action+" cron.service") {
			t.Errorf("%s on a system unit: %v", action, j)
		}
	}
	if u, _ := f.System.Get("cron.service"); u.ActiveState != "active" || u.UnitFileState != "enabled" {
		t.Fatalf("system unit changed: %+v", u)
	}

	// Logs: readable for the user unit; for the system unit journalctl
	// has no permission, which is logs_unavailable, not a server error.
	f.User.Log("inbox-notes.service", 3, "notes: disk full")
	lr := c.do("GET", "/units/local/systemd/inbox-notes/logs?tail=5", nil, nil)
	lines, _ := lr.body["lines"].([]any)
	if lr.status != http.StatusOK || len(lines) == 0 {
		t.Fatalf("logs %d %s", lr.status, lr.raw)
	}
	if last := lines[len(lines)-1].(map[string]any); last["text"] != "notes: disk full" || last["error"] != true {
		t.Fatalf("last line %v", last)
	}
	lr = c.do("GET", "/units/local/systemd/cron/logs?tail=5", nil, nil)
	if lr.status != http.StatusServiceUnavailable || lr.code() != "logs_unavailable" ||
		lr.body["error"].(map[string]any)["details"].(map[string]any)["cause"] != "permission_denied" {
		t.Fatalf("system logs %d %s", lr.status, lr.raw)
	}

	// Validation: templates are refused with their own code.
	bad := "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: tpl}\nspec:\n  provider: systemd\n  systemd: {scope: user, unit: inbox-tunnel@.service}\n"
	if r := c.do("POST", "/units", bad, nil); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("template: %d %s", r.status, r.raw)
	} else if field, code := fieldCode(r); field != "spec.systemd.unit" || code != "template_unit" {
		t.Fatalf("template: %s %s", field, code)
	}

	// Unregistering leaves the unit as it is.
	before = controlCalls(f)
	if j := c.submit("DELETE", "/units/local/systemd/cron", nil, nil); j["state"] != "succeeded" {
		t.Fatalf("delete %v", j)
	}
	if n := controlCalls(f) - before; n != 0 {
		t.Fatalf("unregistering sent %d control calls", n)
	}
	for _, s := range []*systemdtest.Server{f.User, f.System} {
		if v := s.Violations(); len(v) > 0 {
			t.Fatalf("violations %v", v)
		}
	}
}
