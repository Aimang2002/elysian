package api_test

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/config"
	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/provider/systemd/systemdtest"
)

// The watchdog (ADR-0013 section 3, SPEC-0005 3.4) is exercised through the
// real API and the real systemd provider on the fake systemd: restarting an
// access path unit is a stop + start, a recovery judgement, and one more
// start when it does not come back.

// accessJobEnv runs the API with one access path systemd unit at "off" (so
// the ordinary rules let the admin token restart it) and a short watchdog.
func accessJobEnv(t *testing.T) (*env, *systemdtest.Fake, *client) {
	t.Helper()
	f := systemdtest.Start(t)
	f.User.Add(systemdtest.Unit{Name: "frpc.service", ActiveState: "active", UnitFileState: "enabled",
		FragmentPath: f.UnitFile("frpc.service")})
	e := newEnv(t, func(c *config.Config) {
		c.Policy.AccessPath = string(core.AccessPathOff)
		c.Policy.AccessPathRecoveryTimeout = core.Duration(1200 * time.Millisecond)
		c.Providers = map[string]config.ProviderConfig{
			"docker": {Socket: filepath.Join(c.Home, "no-docker.sock")},
			"systemd": {UserBus: f.User.Address(), SystemBus: f.System.Address(), Journalctl: f.Journalctl(),
				CgroupRoot: f.CgroupDir(), Timeout: core.Duration(2 * time.Second),
				Systemctl: f.Systemctl(), SystemdRun: f.SystemdRun(),
				RecoveryStable: core.Duration(150 * time.Millisecond)},
		}
	})
	session := e.client("")
	session.login("admin", adminPassword)
	spec := "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: frpc}\nspec:\n  provider: systemd\n  enabled: true\n  access_path: true\n  systemd: {scope: user, unit: frpc.service}\n"
	if j := session.submit("POST", "/units", spec, nil); j["state"] != "succeeded" {
		t.Fatalf("adopt: %v", j)
	}
	session.waitUnit("/units/local/systemd/frpc", func(s map[string]any) bool { return s["phase"] == "running" })
	return e, f, e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
}

// TestAccessPathWatchdogRecovers: a healthy unit comes back inside the
// budget: the job succeeds, and the log shows one stop and one start.
func TestAccessPathWatchdogRecovers(t *testing.T) {
	_, f, admin := accessJobEnv(t)
	r := admin.do("POST", "/units/local/systemd/frpc/actions/restart", map[string]any{"confirm": "frpc"}, nil)
	if r.status != http.StatusAccepted {
		t.Fatalf("restart: %d %s", r.status, r.raw)
	}
	j := admin.waitJob(r.body["id"].(string))
	if j["state"] != "succeeded" {
		t.Fatalf("restart job: %v", j)
	}
	if n := f.User.CountCalls("org.freedesktop.systemd1.Manager.StartUnit"); n != 1 {
		t.Fatalf("StartUnit called %d times, want 1 (the unit recovered at once)", n)
	}
	if n := f.User.CountCalls("org.freedesktop.systemd1.Manager.StopUnit"); n != 1 {
		t.Fatalf("StopUnit called %d times, want 1", n)
	}
}

// TestAccessPathWatchdogSecondStart: the unit fails its first start, so the
// watchdog starts it once more and the job succeeds on the second attempt.
func TestAccessPathWatchdogSecondStart(t *testing.T) {
	_, f, admin := accessJobEnv(t)
	f.User.Mutate("frpc.service", func(u *systemdtest.Unit) { u.FailStart = true })
	r := admin.do("POST", "/units/local/systemd/frpc/actions/restart", map[string]any{"confirm": "frpc"}, nil)
	if r.status != http.StatusAccepted {
		t.Fatalf("restart: %d %s", r.status, r.raw)
	}
	j := admin.waitJob(r.body["id"].(string))
	if j["state"] != "succeeded" {
		t.Fatalf("restart job: %v", j)
	}
	if n := f.User.CountCalls("org.freedesktop.systemd1.Manager.StartUnit"); n != 2 {
		t.Fatalf("StartUnit called %d times, want 2", n)
	}
}

// TestAccessPathWatchdogFails: the unit never comes back. The job fails
// with the stable reason, once, and the unit stays "should run" so
// supervision keeps trying (ADR-0010) instead of settling on "stopped".
func TestAccessPathWatchdogFails(t *testing.T) {
	_, f, admin := accessJobEnv(t)
	f.User.FailStartsEveryTime("frpc.service", true)
	r := admin.do("POST", "/units/local/systemd/frpc/actions/restart", map[string]any{"confirm": "frpc"}, nil)
	if r.status != http.StatusAccepted {
		t.Fatalf("restart: %d %s", r.status, r.raw)
	}
	j := admin.waitJob(r.body["id"].(string))
	if j["state"] != "failed" {
		t.Fatalf("restart job: %v", j)
	}
	// The failed step carries the stable reason, the job names the unit.
	steps, _ := j["steps"].([]any)
	first := steps[0].(map[string]any)
	if first["error_code"] != core.ReasonAccessPathRecoveryFailed {
		t.Fatalf("step: %v", first)
	}
	if msg, _ := first["error"].(string); !strings.Contains(msg, "did not recover") {
		t.Fatalf("step error: %v", first["error"])
	}
	// Two attempts: one start each.
	if n := f.User.CountCalls("org.freedesktop.systemd1.Manager.StartUnit"); n != 2 {
		t.Fatalf("StartUnit called %d times, want 2 (one per attempt)", n)
	}
	// The unit stays meant to run: the intent is "running", not "stopped".
	v := admin.do("GET", "/units/local/systemd/frpc", nil, nil)
	status := v.body["status"].(map[string]any)
	if status["intent"] != "running" {
		t.Fatalf("intent after a failed watchdog: %v", status["intent"])
	}
}

// TestAccessPathWatchdogRestartIsServerSide: the restart job's steps show a
// stop and a start of the same unit; nothing depends on a browser.
func TestAccessPathWatchdogStopsAndStarts(t *testing.T) {
	_, f, admin := accessJobEnv(t)
	r := admin.do("POST", "/units/local/systemd/frpc/actions/restart", map[string]any{"confirm": "frpc"}, nil)
	admin.waitJob(r.body["id"].(string))
	calls := f.User.Calls()
	var order []string
	for _, c := range calls {
		switch {
		case strings.HasSuffix(c, ".StopUnit"):
			order = append(order, "stop")
		case strings.HasSuffix(c, ".StartUnit"):
			order = append(order, "start")
		}
	}
	if len(order) < 2 || order[0] != "stop" || order[1] != "start" {
		t.Fatalf("call order %v", order)
	}
}
