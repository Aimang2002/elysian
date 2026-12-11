package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/procfs"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs("../../testdata/fixtures/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

type harness struct {
	t      *testing.T
	home   string
	app    *App
	cancel context.CancelFunc
	done   chan error
}

// killLeftovers kills the process groups recorded in run/ by this test's
// managers. Managers never stop services on shutdown, so tests must.
func killLeftovers(t *testing.T, home string) {
	entries, _ := os.ReadDir(filepath.Join(home, "run"))
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(home, "run", e.Name()))
		if err != nil {
			continue
		}
		var rec struct {
			Process *struct {
				PGID int `json:"pgid"`
			} `json:"process"`
		}
		if json.Unmarshal(b, &rec) == nil && rec.Process != nil && rec.Process.PGID > 1 {
			_ = procfs.SignalGroup(rec.Process.PGID, syscall.SIGKILL)
		}
	}
}

func start(t *testing.T, home, bootID string) *harness {
	t.Helper()
	return startWith(t, home, bootID, time.Second)
}

func startWith(t *testing.T, home, bootID string, resync time.Duration) *harness {
	t.Helper()
	return startFull(t, home, bootID, resync, 30*time.Second, false)
}

func startFull(t *testing.T, home, bootID string, resync, settle time.Duration, dev bool) *harness {
	t.Helper()
	return startCfg(t, home, bootID, resync, settle, dev, nil)
}

func startCfg(t *testing.T, home, bootID string, resync, settle time.Duration, dev bool, mod func(*config.Config)) *harness {
	t.Helper()
	return startOpts(t, home, bootID, resync, settle, dev, mod, nil)
}

// startOpts is startCfg with a hook on the manager's options.
func startOpts(t *testing.T, home, bootID string, resync, settle time.Duration, dev bool, mod func(*config.Config), omod func(*Options)) *harness {
	t.Helper()
	cfg := config.Default(home)
	// The docker provider connects as soon as it runs: never to the real
	// daemon (a dial of the default socket panics in tests).
	cfg.Providers = map[string]config.ProviderConfig{"docker": {Socket: filepath.Join(home, "no-docker.sock")}}

	// Never the machine's own /proc, /sys or nvidia-smi (SPEC-0008 3.6).
	fx, _ := filepath.Abs("../../testdata/host/cloud")
	cfg.Host = config.HostConfig{ProcRoot: filepath.Join(fx, "proc"), SysRoot: filepath.Join(fx, "sys"), StatfsFile: filepath.Join(fx, "statfs"),
		NvidiaSMI: filepath.Join(home, "no-nvidia-smi"), Interval: core.Duration(time.Second)}
	cfg.Reconcile.Interval = core.Duration(resync)
	cfg.Boot.SettleTimeout = core.Duration(settle)
	cfg.Boot.StablePeriod = core.Duration(300 * time.Millisecond)
	if mod != nil {
		mod(&cfg)
	}
	// Never the real systemd: buses that do not exist (a dial of a default
	// bus panics in tests).
	if _, ok := cfg.Providers["systemd"]; !ok {
		cfg.Providers["systemd"] = config.ProviderConfig{UserBus: "unix:path=" + filepath.Join(home, "no-user-bus"),
			SystemBus: "unix:path=" + filepath.Join(home, "no-system-bus")}
	}
	cfg.Logs.RotateCheck = core.Duration(100 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	opts := Options{
		BootID:        func() (string, error) { return bootID, nil },
		RepairBackoff: 200 * time.Millisecond,
		LogPoll:       20 * time.Millisecond,
		DisableHTTP:   true,
		DevMode:       dev,
	}
	if omod != nil {
		omod(&opts)
	}
	a, err := New(ctx, cfg, opts)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	h := &harness{t: t, home: home, app: a, cancel: cancel, done: make(chan error, 1)}
	go func() { h.done <- a.Run(ctx) }()
	select {
	case <-a.Ready():
	case err := <-h.done:
		t.Fatalf("manager exited: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("manager not ready")
	}
	t.Cleanup(h.stop)
	return h
}

func (h *harness) stop() {
	if h.cancel == nil {
		return
	}
	h.cancel()
	h.cancel = nil
	select {
	case <-h.done:
	case <-time.After(20 * time.Second):
		h.t.Error("manager did not shut down")
	}
}

func writeUnit(t *testing.T, home, name, body string) {
	t.Helper()
	dir := filepath.Join(home, "units.d")
	_ = os.MkdirAll(dir, 0o750)
	content := fmt.Sprintf("apiVersion: ops/v1\nkind: Unit\nmetadata: {name: %s}\n%s", name, body)
	if err := os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(content), 0o640); err != nil {
		t.Fatal(err)
	}
}

func processUnit(t *testing.T, enabled bool, extra string) string {
	return fmt.Sprintf("spec:\n  provider: process\n  enabled: %v\n%s  process:\n    command: [/bin/sh, %s]\n    restart: {delay: 200ms}\n    stop: {timeout: 2s}\n",
		enabled, extra, fixture(t, "service.sh"))
}

func (h *harness) id(name string) core.UnitID {
	return core.UnitID{Node: core.LocalNode, Provider: "process", Name: name}
}

func (h *harness) waitStatus(name, what string, cond func(core.Status) bool) core.Status {
	h.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var last core.Status
	for time.Now().Before(deadline) {
		if v, ok := h.app.Units.Get(h.id(name)); ok {
			last = v.Status
			if cond(v.Status) {
				return v.Status
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.t.Fatalf("%s: timed out waiting for %s; last status %+v", name, what, last)
	return last
}

var admin = core.Principal{Kind: core.PrincipalUser, ID: "u1", Name: "admin", Role: core.RoleAdmin}

func (h *harness) submit(action core.Action, reason string, names ...string) *core.Job {
	h.t.Helper()
	var ids []core.UnitID
	for _, n := range names {
		ids = append(ids, h.id(n))
	}
	var j *core.Job
	var err error
	for retry := 0; retry < 100; retry++ {
		// The reconciler's own repair job may still hold the unit.
		j, err = h.app.Jobs.Submit(core.WithPrincipal(context.Background(), admin), core.JobRequest{Action: action, Targets: ids, Reason: reason})
		if !core.IsCode(err, core.CodeUnitBusy) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		h.t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		got, err := h.app.Jobs.Get(context.Background(), j.ID)
		if err == nil && got.State.Terminal() {
			return got
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.t.Fatalf("job %s did not finish", j.ID)
	return nil
}

func TestEnabledUnitStartsAndManualStopIsHeld(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	writeUnit(t, home, "svc", processUnit(t, true, ""))
	h := start(t, home, "boot-1")
	st := h.waitStatus("svc", "running", func(s core.Status) bool { return s.Phase == core.PhaseRunning && s.Sync == core.SyncOK })
	if st.Intent != core.IntentRunning || st.Health != core.HealthDisabled {
		t.Fatalf("status %+v", st)
	}
	j := h.submit(core.ActionStop, "maintenance window", "svc")
	if j.State != core.JobSucceeded {
		t.Fatalf("stop job %+v", j)
	}
	st = h.waitStatus("svc", "held", func(s core.Status) bool { return s.Sync == core.SyncHeld })
	if st.Phase != core.PhaseStopped || st.Intent != core.IntentStopped {
		t.Fatalf("status %+v", st)
	}
	time.Sleep(1500 * time.Millisecond) // a full resync later it must still be held
	if v, _ := h.app.Units.Get(h.id("svc")); v.Status.Sync != core.SyncHeld || v.Status.Phase != core.PhaseStopped {
		t.Fatalf("held unit was touched: %+v", v.Status)
	}
	audit, _ := h.app.State.ListAudit(context.Background(), core.AuditQuery{PrincipalID: "u1"})
	if len(audit) == 0 || audit[0].Reason != "maintenance window" || audit[0].Principal.Kind != core.PrincipalUser {
		t.Fatalf("audit %+v", audit)
	}
	// On a new boot the enabled unit was started by the boot.start job,
	// not by an auto-repair.
	jobs, _ := h.app.State.ListJobs(context.Background(), core.JobQuery{})
	var boot *core.Job
	for _, j := range jobs {
		if j.Action == core.ActionBootStart {
			boot = j
		}
	}
	if boot == nil || boot.Principal.ID != "boot" || boot.ReasonCode != core.ReasonBoot || boot.State != core.JobSucceeded {
		t.Fatalf("no successful boot.start job: %+v", boot)
	}
}

func TestAppliedEnabledUnitIsStarted(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	// A long resync interval proves the retry, not the resync, starts it.
	h := startWith(t, home, "boot-1", time.Minute)
	cfg := map[string]any{"process": map[string]any{"command": []any{"/bin/sh", fixture(t, "service.sh")}, "stop": map[string]any{"timeout": "2s"}}}
	u := core.Unit{Metadata: core.Metadata{Name: "fresh"}, Spec: core.Spec{Provider: "process", Enabled: true, Config: cfg}}
	j, err := h.app.Jobs.Submit(core.WithPrincipal(context.Background(), admin), core.JobRequest{Action: core.ActionApply, Spec: &u})
	if err != nil {
		t.Fatal(err)
	}
	_ = j
	// The reconciler's first repair attempt finds the apply job still
	// holding the unit; it must retry instead of waiting for a resync.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if v, ok := h.app.Units.Get(h.id("fresh")); ok && v.Status.Phase == core.PhaseRunning {
			// The repair job carries a stable reason code the UI can localise.
			jobs, _ := h.app.Jobs.List(context.Background(), core.JobQuery{Unit: h.id("fresh")})
			for _, j := range jobs {
				if j.Principal.ID == "reconciler" && j.ReasonCode == core.ReasonAutoRepair {
					return
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	v, _ := h.app.Units.Get(h.id("fresh"))
	t.Fatalf("applied enabled unit not started within 5s: %+v", v.Status)
}

func TestUnhealthyUnitIsRestarted(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	marker := filepath.Join(home, "healthy")
	_ = os.WriteFile(marker, nil, 0o644)
	health := fmt.Sprintf("  health:\n    type: cmd\n    command: [%s, %s]\n    interval: 200ms\n    failures: 2\n    on_unhealthy: restart\n", fixture(t, "check-file.sh"), marker)
	writeUnit(t, home, "web", processUnit(t, true, health))
	h := start(t, home, "boot-1")
	first := h.waitStatus("web", "healthy", func(s core.Status) bool { return s.Health == core.HealthHealthy && s.Sync == core.SyncOK })
	_ = os.Remove(marker)
	h.waitStatus("web", "unhealthy", func(s core.Status) bool { return s.Health == core.HealthUnhealthy })
	second := h.waitStatus("web", "restarted", func(s core.Status) bool { return s.Phase == core.PhaseRunning && s.PID != first.PID })
	_ = second
	jobs, _ := h.app.Jobs.List(context.Background(), core.JobQuery{Unit: h.id("web")})
	found := false
	for _, j := range jobs {
		if j.Action == core.ActionRestart && j.Principal.ID == "reconciler" && strings.Contains(j.Reason, "on_unhealthy") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no restart job by the reconciler: %+v", jobs)
	}
	_ = os.WriteFile(marker, nil, 0o644)
	h.waitStatus("web", "healthy again", func(s core.Status) bool { return s.Health == core.HealthHealthy })
}

func TestHandEditsAndInvalidFiles(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	h := start(t, home, "boot-1")
	writeUnit(t, home, "late", processUnit(t, false, ""))
	st := h.waitStatus("late", "appears", func(s core.Status) bool { return s.Phase == core.PhaseStopped })
	if st.Sync != core.SyncOK || st.Intent != core.IntentStopped {
		t.Fatalf("status %+v", st)
	}
	// A broken edit keeps the previous definition and is reported.
	if err := os.WriteFile(filepath.Join(home, "units.d", "late.yaml"), []byte("apiVersion: ops/v1\nkind: Unit\nmetadata: {name: late\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	var invalid []core.Event
	for time.Now().Before(deadline) && len(invalid) == 0 {
		time.Sleep(100 * time.Millisecond)
		invalid, _ = h.app.State.ListEvents(context.Background(), core.EventQuery{Types: []core.EventType{core.EventSpecInvalid}})
	}
	if len(invalid) == 0 || invalid[0].Data["file"] != "late.yaml" {
		t.Fatalf("spec.invalid not recorded: %+v", invalid)
	}
	if _, ok := h.app.Units.Get(h.id("late")); !ok {
		t.Fatal("unit disappeared after an invalid edit")
	}
	if probs := h.app.Specs.Problems(context.Background()); len(probs) != 1 {
		t.Fatalf("problems %+v", probs)
	}
	// Saving a cyclic spec through the store is rejected.
	a := core.Unit{Metadata: core.Metadata{Name: "a"}, Spec: core.Spec{Provider: "process", Config: map[string]any{"process": map[string]any{"command": []any{"/bin/true"}}}}}
	b := a
	b.Metadata.Name = "b"
	b.Spec.DependsOn = []core.Dependency{{Unit: "a"}}
	if err := h.app.Specs.Put(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if err := h.app.Specs.Put(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	a.Spec.DependsOn = []core.Dependency{{Unit: "b"}}
	if err := h.app.Specs.Put(context.Background(), a); !core.IsCode(err, core.CodeDependencyCycle) {
		t.Fatalf("cyclic spec: %v", err)
	}
}

func TestBatchStartFollowsDependencies(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	writeUnit(t, home, "db", processUnit(t, false, ""))
	writeUnit(t, home, "api", processUnit(t, false, "  depends_on: [db]\n"))
	writeUnit(t, home, "web", processUnit(t, false, "  depends_on: [{unit: api, condition: started}]\n"))
	h := start(t, home, "boot-1")
	j := h.submit(core.ActionStart, "bring up the stack", "web", "db", "api")
	if j.State != core.JobSucceeded || len(j.Plan.Layers) != 3 {
		t.Fatalf("job %+v", j)
	}
	var started []time.Time
	for _, n := range []string{"db", "api", "web"} {
		st := h.waitStatus(n, "running", func(s core.Status) bool { return s.Phase == core.PhaseRunning })
		started = append(started, st.StartedAt)
	}
	if started[0].After(started[1]) || started[1].After(started[2]) {
		t.Fatalf("start order wrong: %v", started)
	}
	h.submit(core.ActionStop, "tear down", "db", "api", "web")
}

func TestBootSessionResetsIntent(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	writeUnit(t, home, "svc", processUnit(t, true, ""))

	h := start(t, home, "boot-A")
	if !h.app.NewBoot {
		t.Fatal("first start must be a new boot")
	}
	h.waitStatus("svc", "running", func(s core.Status) bool { return s.Phase == core.PhaseRunning && s.Sync == core.SyncOK })
	h.submit(core.ActionStop, "pause", "svc")
	h.stop()

	// Manager restart within the same boot: the manual stop is kept.
	h = start(t, home, "boot-A")
	if h.app.NewBoot {
		t.Fatal("same boot reported as new")
	}
	time.Sleep(1500 * time.Millisecond)
	if v, _ := h.app.Units.Get(h.id("svc")); v.Status.Sync != core.SyncHeld {
		t.Fatalf("manual stop lost across manager restart: %+v", v.Status)
	}
	h.stop()

	// A new boot resets intent to enabled and the unit is started.
	h = start(t, home, "boot-B")
	if !h.app.NewBoot {
		t.Fatal("boot-B not detected")
	}
	h.waitStatus("svc", "running after boot", func(s core.Status) bool { return s.Phase == core.PhaseRunning && s.Intent == core.IntentRunning })
	deadline := time.Now().Add(10 * time.Second)
	var b *core.BootSession
	for time.Now().Before(deadline) {
		b, _ = h.app.State.GetBoot(context.Background(), "boot-B")
		if b != nil && !b.SettledAt.IsZero() {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if b == nil || b.SettledAt.IsZero() || len(b.Units) != 1 || b.Units[0].Outcome != "ready" || b.Units[0].ReadyAt.IsZero() {
		t.Fatalf("boot session %+v", b)
	}
	boots, _ := h.app.State.ListBoots(context.Background(), 10)
	if len(boots) != 2 {
		t.Fatalf("boots %+v", boots)
	}
}

func TestSecondManagerIsRefused(t *testing.T) {
	home := t.TempDir()
	start(t, home, "boot-1")
	_, err := New(context.Background(), config.Default(home), Options{BootID: func() (string, error) { return "boot-1", nil }})
	if !core.IsCode(err, core.CodeConflict) {
		t.Fatalf("second manager: %v", err)
	}
}
