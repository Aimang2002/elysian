package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/provider/systemd/systemdtest"
)

func startSystemd(t *testing.T, home string, bootID string) (*harness, *systemdtest.Fake) {
	t.Helper()
	f := systemdtest.Start(t)
	h := startCfg(t, home, bootID, time.Second, 3*time.Second, false, func(c *config.Config) {
		c.Providers = map[string]config.ProviderConfig{
			"docker":  {Socket: filepath.Join(home, "no-docker.sock")},
			"systemd": {UserBus: f.User.Address(), SystemBus: f.System.Address(), Journalctl: f.Journalctl(), Timeout: core.Duration(2 * time.Second)},
		}
	})
	return h, f
}

func sysdID(name string) core.UnitID {
	return core.UnitID{Node: core.LocalNode, Provider: "systemd", Name: name}
}

func sysdUnit(scope, unit string, enabled bool) string {
	return fmt.Sprintf("spec:\n  provider: systemd\n  enabled: %v\n  systemd: {scope: %s, unit: %s}\n", enabled, scope, unit)
}

func (h *harness) waitSysd(name, what string, within time.Duration, cond func(core.Status) bool) core.Status {
	h.t.Helper()
	deadline := time.Now().Add(within)
	var last core.Status
	for time.Now().Before(deadline) {
		if v, ok := h.app.Units.Get(sysdID(name)); ok {
			last = v.Status
			if cond(v.Status) {
				return v.Status
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatalf("%s: no %s within %s; last %+v", name, what, within, last)
	return last
}

func calls(f *systemdtest.Fake, member string) int {
	return f.User.CountCalls("org.freedesktop.systemd1.Manager."+member) + f.System.CountCalls("org.freedesktop.systemd1.Manager."+member)
}

// TestSystemdUnits: user units are observed, pushed, controlled and not
// auto-repaired; system units offer only what the system allows the
// panel's account (here nothing) and a forced control fails forbidden;
// the bus going away only
// affects systemd units; unregistering stops nothing.
func TestSystemdUnits(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	h, f := startSystemd(t, home, "boot-1")
	h.waitSettled("boot-1")
	f.User.Add(systemdtest.Unit{Name: "web.service", ActiveState: "active", UnitFileState: "enabled", FragmentPath: f.UnitFile("web.service")})
	f.User.Add(systemdtest.Unit{Name: "worker.service", ActiveState: "inactive", UnitFileState: "enabled", FragmentPath: f.UnitFile("worker.service")})
	f.System.Add(systemdtest.Unit{Name: "cron.service", ActiveState: "active", UnitFileState: "enabled", FragmentPath: "/lib/systemd/system/cron.service"})
	writeUnit(t, home, "web", sysdUnit("user", "web.service", true))
	writeUnit(t, home, "worker", sysdUnit("user", "worker.service", true))
	writeUnit(t, home, "cron", sysdUnit("system", "cron.service", true))
	writeUnit(t, home, "proc", processUnit(t, true, ""))
	h.waitSysd("web", "running", 5*time.Second, func(s core.Status) bool { return s.Phase == core.PhaseRunning && s.Sync == core.SyncOK })
	h.waitSysd("cron", "running", 5*time.Second, func(s core.Status) bool { return s.Phase == core.PhaseRunning })
	st := h.waitSysd("worker", "drifted", 5*time.Second, func(s core.Status) bool { return s.Sync == core.SyncDrifted })
	if st.BootMismatch {
		t.Fatal("boot mismatch for a consistent unit")
	}
	// Not auto-repaired: systemd has its own Restart=.
	time.Sleep(1500 * time.Millisecond)
	if n := calls(f, "StartUnit"); n != 0 {
		t.Fatalf("a systemd unit was started by auto-repair (%d)", n)
	}

	// A change outside the panel arrives within a second.
	_ = f.User.SetState("web.service", "inactive")
	h.waitSysd("web", "stopped", time.Second, func(s core.Status) bool { return s.Phase == core.PhaseStopped })
	_ = f.User.SetState("web.service", "active")
	h.waitSysd("web", "running", time.Second, func(s core.Status) bool { return s.Phase == core.PhaseRunning })

	// Control through jobs.
	if j := h.job(core.ActionStart, sysdID("worker")); j.State != core.JobSucceeded {
		t.Fatalf("start %+v", j)
	}
	h.waitSysd("worker", "running", 2*time.Second, func(s core.Status) bool { return s.Phase == core.PhaseRunning && s.Sync == core.SyncOK })
	if j := h.job(core.ActionRestart, sysdID("worker")); j.State != core.JobSucceeded {
		t.Fatalf("restart %+v", j)
	}
	if j := h.job(core.ActionDisable, sysdID("worker")); j.State != core.JobSucceeded {
		t.Fatalf("disable %+v", j)
	}
	if u, _ := f.User.Get("worker.service"); u.UnitFileState != "disabled" || u.ActiveState != "active" {
		t.Fatalf("after disable %+v", u)
	}
	h.waitSysd("worker", "boot setting", 2*time.Second, func(s core.Status) bool {
		return s.BootSetting != nil && s.BootSetting.Value == "disabled" && !s.BootMismatch
	})

	// System units: the fake system manager refuses controls as systemd
	// does for an account polkit does not allow, and there is no polkit
	// to ask (SPEC-0015). No control is offered, a forced one fails
	// with the system's refusal, a batch skips the unit.
	ctx := core.WithPrincipal(context.Background(), admin)
	h.waitSysd("cron", "not permitted", 3*time.Second, func(s core.Status) bool {
		return len(s.CapabilityNotes) == 4 && s.CapabilityNotes[0].Code == "system_scope_not_permitted"
	})
	for _, a := range []core.Action{core.ActionStart, core.ActionStop, core.ActionRestart, core.ActionDisable} {
		j := h.job(a, sysdID("cron"))
		if j.State != core.JobFailed || len(j.Steps) != 1 || !strings.Contains(j.Steps[0].Error, "the system does not allow it to") {
			t.Fatalf("%s on a system unit: %+v", a, j)
		}
	}
	j, err := h.app.Jobs.Submit(ctx, core.JobRequest{Action: core.ActionStop, Targets: []core.UnitID{sysdID("cron"), sysdID("web")}, SkipSatisfied: true})
	if err != nil {
		t.Fatal(err)
	}
	j = h.waitJob(j.ID)
	for _, s := range j.Steps {
		if s.Unit.Name == "cron" && (s.State != core.StepSkipped || s.SkipCode != core.SkipUnsupported) {
			t.Fatalf("batch step for the system unit %+v", s)
		}
	}
	if u, _ := f.System.Get("cron.service"); u.ActiveState != "active" {
		t.Fatal("the system unit was stopped")
	}

	// The user bus goes away: only user units are unknown.
	f.User.Down()
	st = h.waitSysd("worker", "unavailable", 3*time.Second, func(s core.Status) bool { return s.ReasonCode == core.ReasonSystemdUnavailable })
	if st.Phase != core.PhaseUnknown || st.Sync != core.SyncUnknown || st.Drift != "" {
		t.Fatalf("an unobservable unit must be unknown: %+v", st)
	}
	if v, _ := h.app.Units.Get(sysdID("cron")); v.Status.ProviderUnavailable {
		t.Fatal("the system unit is affected by the user bus")
	}
	if v, _ := h.app.Units.Get(h.id("proc")); v.Status.Phase != core.PhaseRunning {
		t.Fatalf("process unit affected: %+v", v.Status)
	}
	if err := f.User.Up(); err != nil {
		t.Fatal(err)
	}
	h.waitSysd("worker", "recovered", 5*time.Second, func(s core.Status) bool { return s.Phase == core.PhaseRunning && s.ReasonCode == "" })

	// Unregistering stops nothing.
	stops := calls(f, "StopUnit")
	if j := h.job(core.ActionDelete, sysdID("worker")); j.State != core.JobSucceeded {
		t.Fatalf("delete %+v", j)
	}
	if calls(f, "StopUnit") != stops {
		t.Fatal("deleting a systemd unit stopped it")
	}
	if u, _ := f.User.Get("worker.service"); u.ActiveState != "active" {
		t.Fatalf("after unregister %+v", u)
	}
	if _, err := os.Stat(filepath.Join(home, "units.d", "worker.yaml")); !os.IsNotExist(err) {
		t.Fatal("spec not deleted")
	}
}

// TestSystemdBoot: at boot, user units systemd already started are
// skipped as running; the ones that did not start are started.
func TestSystemdBoot(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	writeUnit(t, home, "up", sysdUnit("user", "up.service", true))
	writeUnit(t, home, "down", sysdUnit("user", "down.service", true))
	f := systemdtest.Start(t)
	f.User.Add(systemdtest.Unit{Name: "up.service", ActiveState: "active", UnitFileState: "enabled", FragmentPath: f.UnitFile("up.service")})
	f.User.Add(systemdtest.Unit{Name: "down.service", ActiveState: "inactive", UnitFileState: "enabled", FragmentPath: f.UnitFile("down.service")})
	h := startCfg(t, home, "boot-9", time.Second, 5*time.Second, false, func(c *config.Config) {
		c.Providers = map[string]config.ProviderConfig{
			"docker":  {Socket: filepath.Join(home, "no-docker.sock")},
			"systemd": {UserBus: f.User.Address(), SystemBus: f.System.Address(), Journalctl: f.Journalctl()},
		}
	})
	h.waitSysd("down", "started at boot", 5*time.Second, func(s core.Status) bool { return s.Phase == core.PhaseRunning })
	if n := f.User.CountCalls("org.freedesktop.systemd1.Manager.StartUnit"); n != 1 {
		t.Fatalf("%d start calls, want 1 (only the unit that was down)", n)
	}
}
