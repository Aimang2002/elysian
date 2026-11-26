package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/config"
	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/provider/docker/dockertest"
)

func startDocker(t *testing.T, home string) (*harness, *dockertest.Server) {
	t.Helper()
	d := dockertest.Start(t)
	h := startCfg(t, home, "boot-1", time.Second, 2*time.Second, false, func(c *config.Config) {
		c.Providers = map[string]config.ProviderConfig{"docker": {Socket: d.Socket(), Timeout: core.Duration(2 * time.Second)}}
	})
	h.waitSettled("boot-1")
	return h, d
}

func dockerID(name string) core.UnitID {
	return core.UnitID{Node: core.LocalNode, Provider: "docker", Name: name}
}

func dockerUnit(container string, enabled bool) string {
	return fmt.Sprintf("spec:\n  provider: docker\n  enabled: %v\n  docker: {container: %s}\n", enabled, container)
}

func (h *harness) waitDocker(name, what string, cond func(core.Status) bool) core.Status {
	h.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var last core.Status
	for time.Now().Before(deadline) {
		if v, ok := h.app.Units.Get(dockerID(name)); ok {
			last = v.Status
			if cond(v.Status) {
				return v.Status
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.t.Fatalf("%s: timed out waiting for %s; last %+v", name, what, last)
	return last
}

func (h *harness) job(action core.Action, ids ...core.UnitID) *core.Job {
	h.t.Helper()
	var j *core.Job
	var err error
	for retry := 0; retry < 100; retry++ {
		j, err = h.app.Jobs.Submit(core.WithPrincipal(context.Background(), admin), core.JobRequest{Action: action, Targets: ids, Reason: "test"})
		if !core.IsCode(err, core.CodeUnitBusy) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		h.t.Fatal(err)
	}
	return h.waitJob(j.ID)
}

func count(reqs []string, suffix string) int {
	n := 0
	for _, r := range reqs {
		if strings.HasSuffix(r, suffix) {
			n++
		}
	}
	return n
}

func TestDockerUnitControlAndUnregister(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	h, d := startDocker(t, home)
	d.Add(dockertest.Container{Name: "web", Status: "exited", RestartPolicy: "unless-stopped", Env: []string{"OPS_FAKE_SECRET=" + dockertest.Secret}})
	// Registered after the boot settled: enabled, stopped, and still not
	// started, because docker units are not auto-repaired.
	writeUnit(t, home, "web", dockerUnit("web", true))
	st := h.waitDocker("web", "observed", func(s core.Status) bool { return s.Phase == core.PhaseExited })
	if st.Sync != core.SyncDrifted {
		t.Fatalf("sync %s", st.Sync)
	}
	time.Sleep(1500 * time.Millisecond)
	if n := count(d.Requests(), "/start"); n != 0 {
		t.Fatalf("a docker unit was started by auto-repair (%d)", n)
	}
	if j := h.job(core.ActionStart, dockerID("web")); j.State != core.JobSucceeded {
		t.Fatalf("start %+v", j)
	}
	h.waitDocker("web", "running", func(s core.Status) bool { return s.Phase == core.PhaseRunning && s.PID > 0 })
	if j := h.job(core.ActionStop, dockerID("web")); j.State != core.JobSucceeded {
		t.Fatalf("stop %+v", j)
	}
	st = h.waitDocker("web", "held", func(s core.Status) bool { return s.Sync == core.SyncHeld })
	if c, _ := d.Get("web"); c.Status != "exited" || c.RestartPolicy != "unless-stopped" {
		t.Fatalf("container after stop %+v", c)
	}
	// Unregistering never stops the container.
	_ = d.Mutate("web", "start", func(c *dockertest.Container) { c.Status = "running" })
	h.waitDocker("web", "running again", func(s core.Status) bool { return s.Phase == core.PhaseRunning })
	stopsBefore := count(d.Requests(), "/stop")
	dry, err := h.app.Jobs.Submit(core.WithPrincipal(context.Background(), admin), core.JobRequest{Action: core.ActionDelete, Targets: []core.UnitID{dockerID("web")}, DryRun: true})
	if err != nil || dry.Preflight == nil || len(dry.Preflight.Effects) != 1 || dry.Preflight.Effects[0].Code != core.EffectDeleteConfigOnly {
		t.Fatalf("delete preflight %+v %v", dry, err)
	}
	if j := h.job(core.ActionDelete, dockerID("web")); j.State != core.JobSucceeded {
		t.Fatalf("delete %+v", j)
	}
	if n := count(d.Requests(), "/stop") - stopsBefore; n != 0 {
		t.Fatalf("deleting a docker unit stopped the container (%d stop requests)", n)
	}
	if c, ok := d.Get("web"); !ok || c.Status != "running" {
		t.Fatalf("container after unregister %+v %v", c, ok)
	}
	if _, err := os.Stat(filepath.Join(home, "units.d", "web.yaml")); !os.IsNotExist(err) {
		t.Fatal("spec not deleted")
	}
	assertNoSecret(t, home)
}

// assertNoSecret greps the manager's whole state directory (database,
// specs, run records, logs) for the fake secret.
func assertNoSecret(t *testing.T, home string) {
	t.Helper()
	_ = filepath.Walk(home, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() || fi.Mode()&os.ModeSocket != 0 {
			return nil
		}
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), dockertest.Secret) {
			t.Errorf("the fake secret is stored in %s", p)
		}
		return nil
	})
}

func TestDockerBootSettingMirrorAndMismatch(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	h, d := startDocker(t, home)
	d.Add(dockertest.Container{Name: "bot", Status: "running", RestartPolicy: "unless-stopped"})
	writeUnit(t, home, "bot", dockerUnit("bot", true))
	st := h.waitDocker("bot", "observed", func(s core.Status) bool { return s.BootSetting != nil })
	if st.BootMismatch {
		t.Fatal("mismatch right after registering a consistent unit")
	}
	// The panel switch changes the container's restart policy.
	if j := h.job(core.ActionDisable, dockerID("bot")); j.State != core.JobSucceeded {
		t.Fatalf("disable %+v", j)
	}
	if c, _ := d.Get("bot"); c.RestartPolicy != "no" || c.Status != "running" {
		t.Fatalf("after disable %+v", c)
	}
	h.waitDocker("bot", "no mismatch", func(s core.Status) bool { return s.BootSetting.Value == "no" && !s.BootMismatch })
	// Changed outside the panel: detected through the event, not fixed.
	_ = d.SetPolicy("bot", "always")
	h.waitDocker("bot", "mismatch", func(s core.Status) bool { return s.BootMismatch })
	if c, _ := d.Get("bot"); c.RestartPolicy != "always" {
		t.Fatal("mismatch was repaired automatically")
	}
	// Pull: the panel follows the container; the container is untouched.
	updates := count(d.Requests(), "/update")
	if j := h.job(core.ActionBootPull, dockerID("bot")); j.State != core.JobSucceeded {
		t.Fatalf("pull %+v", j)
	}
	h.waitDocker("bot", "pulled", func(s core.Status) bool { return !s.BootMismatch })
	if v, _ := h.app.Units.Get(dockerID("bot")); !v.Unit.Spec.Enabled {
		t.Fatal("pull did not enable the unit")
	}
	if count(d.Requests(), "/update") != updates {
		t.Fatal("pull changed the container")
	}
	// Push: the container follows the panel; the spec is untouched.
	_ = d.SetPolicy("bot", "no")
	h.waitDocker("bot", "mismatch again", func(s core.Status) bool { return s.BootMismatch })
	specBefore, _ := os.ReadFile(filepath.Join(home, "units.d", "bot.yaml"))
	if j := h.job(core.ActionBootPush, dockerID("bot")); j.State != core.JobSucceeded {
		t.Fatalf("push %+v", j)
	}
	if c, _ := d.Get("bot"); c.RestartPolicy != "unless-stopped" {
		t.Fatalf("push set %s", c.RestartPolicy)
	}
	h.waitDocker("bot", "pushed", func(s core.Status) bool { return !s.BootMismatch })
	if specAfter, _ := os.ReadFile(filepath.Join(home, "units.d", "bot.yaml")); string(specAfter) != string(specBefore) {
		t.Fatal("push changed the spec")
	}
}

func TestDockerUnavailableOnlyAffectsDockerUnits(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	h, d := startDocker(t, home)
	d.Add(dockertest.Container{Name: "c", Status: "running", RestartPolicy: "unless-stopped"})
	writeUnit(t, home, "c", dockerUnit("c", true))
	writeUnit(t, home, "proc", processUnit(t, true, ""))
	h.waitDocker("c", "running", func(s core.Status) bool { return s.Phase == core.PhaseRunning })
	h.waitStatus("proc", "running", func(s core.Status) bool { return s.Phase == core.PhaseRunning && s.Sync == core.SyncOK })
	d.Close()
	st := h.waitDocker("c", "unavailable", func(s core.Status) bool { return s.ReasonCode == core.ReasonDockerUnavailable })
	if st.Phase != core.PhaseUnknown || st.Sync != core.SyncUnknown || st.Drift != "" {
		t.Fatalf("an unobservable unit must be unknown, not drifted: %+v", st)
	}
	if v, _ := h.app.Units.Get(h.id("proc")); v.Status.Phase != core.PhaseRunning || v.Status.Sync != core.SyncOK {
		t.Fatalf("process unit affected: %+v", v.Status)
	}
	if err := d.Listen(); err != nil {
		t.Fatal(err)
	}
	h.waitDocker("c", "recovered", func(s core.Status) bool { return s.Phase == core.PhaseRunning && s.ReasonCode == "" })
}

func TestHealthIsClearedWhenAUnitStops(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	h, d := startDocker(t, home)
	marker := filepath.Join(home, "ok")
	_ = os.WriteFile(marker, nil, 0o644)
	health := fmt.Sprintf("  health:\n    type: cmd\n    command: [%s, %s]\n    interval: 100ms\n", fixture(t, "check-file.sh"), marker)
	writeUnit(t, home, "proc", processUnit(t, true, health))
	h.waitStatus("proc", "healthy", func(s core.Status) bool { return s.Health == core.HealthHealthy })
	h.submit(core.ActionStop, "test", "proc")
	st := h.waitStatus("proc", "stopped", func(s core.Status) bool { return s.Phase == core.PhaseStopped })
	time.Sleep(300 * time.Millisecond) // a probe interval or two
	if v, _ := h.app.Units.Get(h.id("proc")); v.Status.Health != core.HealthUnknown {
		t.Fatalf("process: health after stop %s (%+v)", v.Status.Health, st)
	}
	// The container's own HEALTHCHECK goes too when it stops.
	d.Add(dockertest.Container{Name: "hc", Status: "running", Health: "healthy", RestartPolicy: "unless-stopped"})
	writeUnit(t, home, "hc", dockerUnit("hc", true))
	h.waitDocker("hc", "healthy", func(s core.Status) bool { return s.Health == core.HealthHealthy })
	h.job(core.ActionStop, dockerID("hc"))
	h.waitDocker("hc", "health cleared", func(s core.Status) bool { return s.Phase == core.PhaseExited && s.Health == core.HealthDisabled })
}

func TestDockerPreflight(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	h, d := startDocker(t, home)
	d.Add(dockertest.Container{Name: "here", Status: "exited", RestartPolicy: "unless-stopped"})
	mk := func(name, container string) core.Unit {
		return core.Unit{Metadata: core.Metadata{Name: name}, Spec: core.Spec{Provider: "docker", Enabled: true,
			Config: map[string]any{"docker": map[string]any{"container": container}}}}
	}
	ctx := core.WithPrincipal(context.Background(), admin)
	u := mk("here", "here")
	j, err := h.app.Jobs.Submit(ctx, core.JobRequest{Action: core.ActionApply, Spec: &u, DryRun: true})
	if err != nil || len(j.Preflight.Warnings) != 0 || j.Preflight.Effects[0].Code != core.EffectCreateUntouched {
		t.Fatalf("existing container: %+v %v", j, err)
	}
	g := mk("gone", "gone")
	j, err = h.app.Jobs.Submit(ctx, core.JobRequest{Action: core.ActionApply, Spec: &g, DryRun: true})
	if err != nil || len(j.Preflight.Warnings) != 1 || j.Preflight.Warnings[0].Code != "container_missing" {
		t.Fatalf("missing container: %+v %v", j, err)
	}
	// Registering never starts or stops anything.
	real, err := h.app.Jobs.Submit(ctx, core.JobRequest{Action: core.ActionApply, Spec: &u})
	if err != nil {
		t.Fatal(err)
	}
	if got := h.waitJob(real.ID); got.State != core.JobSucceeded {
		t.Fatalf("apply %+v", got)
	}
	h.waitDocker("here", "observed", func(s core.Status) bool { return s.Phase == core.PhaseExited })
	time.Sleep(time.Second)
	if n := count(d.Requests(), "/start") + count(d.Requests(), "/stop"); n != 0 {
		t.Fatalf("control requests %d", n)
	}
}
