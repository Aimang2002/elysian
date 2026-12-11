package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

func (h *harness) apply(u core.Unit, restart bool) *core.Job {
	h.t.Helper()
	var j *core.Job
	var err error
	for retry := 0; retry < 100; retry++ {
		// The reconciler's own repair job may still hold the unit.
		j, err = h.app.Jobs.Submit(core.WithPrincipal(context.Background(), admin), core.JobRequest{Action: core.ActionApply, Spec: &u, RestartAfter: restart, Reason: "edit"})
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

func (h *harness) waitJob(id string) *core.Job {
	h.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		got, err := h.app.Jobs.Get(context.Background(), id)
		if err == nil && got.State.Terminal() {
			return got
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.t.Fatalf("job %s did not finish", id)
	return nil
}

func fixtureUnit(t *testing.T, name string, enabled bool, env map[string]any) core.Unit {
	proc := map[string]any{"command": []any{"/bin/sh", fixture(t, "service.sh")}, "stop": map[string]any{"timeout": "2s"}}
	if env != nil {
		proc["env"] = env
	}
	return core.Unit{APIVersion: core.APIVersion, Kind: core.KindUnit, Metadata: core.Metadata{Name: name, Title: "first"},
		Spec: core.Spec{Provider: "process", Enabled: enabled, Config: map[string]any{"process": proc}}}
}

func effectCodes(j *core.Job) []string {
	var out []string
	if j.Preflight != nil {
		for _, e := range j.Preflight.Effects {
			out = append(out, e.Code)
		}
	}
	return out
}

func TestRestartRequiredAndEditEffects(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	h := start(t, home, "boot-1")
	u := fixtureUnit(t, "edit", true, nil)

	dry, err := h.app.Jobs.Submit(core.WithPrincipal(context.Background(), admin), core.JobRequest{Action: core.ActionApply, Spec: &u, DryRun: true})
	if err != nil || strings.Join(effectCodes(dry), ",") != core.EffectCreateAndStart {
		t.Fatalf("create preflight %v %v", effectCodes(dry), err)
	}
	h.apply(u, false)
	st := h.waitStatus("edit", "running", func(s core.Status) bool { return s.Phase == core.PhaseRunning })
	pid := st.PID

	// Title only: applies now, same process, no restart needed.
	u.Metadata.Title = "second"
	h.apply(u, false)
	st = h.waitStatus("edit", "title applied", func(s core.Status) bool {
		v, _ := h.app.Units.Get(h.id("edit"))
		return v.Unit.Metadata.Title == "second"
	})
	if st.PID != pid || st.RestartRequired {
		t.Fatalf("title change touched the process: %+v", st)
	}

	// Command change: dry run says restart required; after saving the old
	// process keeps running and the status says so.
	u2 := fixtureUnit(t, "edit", true, map[string]any{"FIXTURE_PRINT_ENV": "VERSION", "VERSION": "2"})
	u2.Metadata.Title = "second"
	dry, err = h.app.Jobs.Submit(core.WithPrincipal(context.Background(), admin), core.JobRequest{Action: core.ActionApply, Spec: &u2, DryRun: true})
	if err != nil || !strings.Contains(strings.Join(effectCodes(dry), ","), core.EffectRestartRequired) {
		t.Fatalf("edit preflight %v %v", effectCodes(dry), err)
	}
	j := h.apply(u2, false)
	if j.SpecBefore == nil || j.SpecBefore.Metadata.Title != "second" || j.Spec == nil {
		t.Fatalf("job lacks before/after: %+v", j)
	}
	st = h.waitStatus("edit", "restart required", func(s core.Status) bool { return s.RestartRequired })
	if st.PID != pid {
		t.Fatal("saving restarted the process")
	}
	audit, _ := h.app.State.ListAudit(context.Background(), core.AuditQuery{Unit: h.id("edit")})
	found := false
	for _, a := range audit {
		if a.JobID == j.ID && a.Details["spec_before"] != nil && a.Details["spec_after"] != nil {
			b, _ := json.Marshal(a.Details["spec_after"])
			found = strings.Contains(string(b), `"VERSION":"2"`)
		}
	}
	if !found {
		t.Fatalf("audit lacks the configuration before/after: %+v", audit)
	}

	// Still known after a manager restart.
	h.stop()
	h = start(t, home, "boot-1")
	st = h.waitStatus("edit", "re-adopted, restart still required", func(s core.Status) bool { return s.Adopted && s.RestartRequired })
	if st.PID != pid {
		t.Fatalf("pid changed across manager restart: %d -> %d", pid, st.PID)
	}

	// Save and restart: new process with the new spec, flag cleared.
	u2.Metadata.Title = "third"
	dry, _ = h.app.Jobs.Submit(core.WithPrincipal(context.Background(), admin), core.JobRequest{Action: core.ActionApply, Spec: &u2, DryRun: true, RestartAfter: true})
	_ = dry
	h.apply(u2, true)
	st = h.waitStatus("edit", "restarted with new spec", func(s core.Status) bool {
		return s.Phase == core.PhaseRunning && s.PID != pid && !s.RestartRequired
	})
	_ = st
}

func TestBootToggleAndStopSemantics(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	h := start(t, home, "boot-1")
	h.apply(fixtureUnit(t, "svc", true, nil), false)
	st := h.waitStatus("svc", "running", func(s core.Status) bool { return s.Phase == core.PhaseRunning })
	pid := st.PID

	submit := func(req core.JobRequest) *core.Job {
		req.Targets = []core.UnitID{h.id("svc")}
		var j *core.Job
		var err error
		for i := 0; i < 100; i++ {
			j, err = h.app.Jobs.Submit(core.WithPrincipal(context.Background(), admin), req)
			if !core.IsCode(err, core.CodeUnitBusy) {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if err != nil {
			t.Fatal(err)
		}
		return h.waitJob(j.ID)
	}
	if j := submit(core.JobRequest{Action: core.ActionDisable}); j.State != core.JobSucceeded || j.Decision.Risk != core.RiskR2 {
		t.Fatalf("disable %+v", j)
	}
	time.Sleep(300 * time.Millisecond)
	v, _ := h.app.Units.Get(h.id("svc"))
	if v.Unit.Spec.Enabled || v.Status.PID != pid {
		t.Fatalf("disable touched the process or did not save: %+v", v)
	}
	submit(core.JobRequest{Action: core.ActionEnable})
	h.waitStatus("svc", "enabled again", func(core.Status) bool { v, _ := h.app.Units.Get(h.id("svc")); return v.Unit.Spec.Enabled })

	// Plain stop of an enabled unit: held.
	submit(core.JobRequest{Action: core.ActionStop})
	h.waitStatus("svc", "held", func(s core.Status) bool { return s.Sync == core.SyncHeld })
	// Start and enable; then stop and disable: both effects, sync ok.
	off := false
	submit(core.JobRequest{Action: core.ActionStart})
	h.waitStatus("svc", "running", func(s core.Status) bool { return s.Phase == core.PhaseRunning })
	j := submit(core.JobRequest{Action: core.ActionStop, SetEnabled: &off})
	if j.Decision.Risk != core.RiskR2 || j.SetEnabled == nil {
		t.Fatalf("stop+disable %+v", j)
	}
	st = h.waitStatus("svc", "stopped and disabled", func(s core.Status) bool {
		v, _ := h.app.Units.Get(h.id("svc"))
		return s.Phase == core.PhaseStopped && !v.Unit.Spec.Enabled && s.Sync == core.SyncOK
	})
	on := true
	j = submit(core.JobRequest{Action: core.ActionStart, SetEnabled: &on})
	if j.Decision.Risk != core.RiskR2 {
		t.Fatalf("start+enable risk %s", j.Decision.Risk)
	}
	h.waitStatus("svc", "running and enabled", func(s core.Status) bool {
		v, _ := h.app.Units.Get(h.id("svc"))
		return s.Phase == core.PhaseRunning && v.Unit.Spec.Enabled
	})
}

func TestPreflightWarningsNeedPermission(t *testing.T) {
	home := t.TempDir()
	h := start(t, home, "boot-1")
	u := core.Unit{Metadata: core.Metadata{Name: "probe"}, Spec: core.Spec{Provider: "process",
		Config: map[string]any{"process": map[string]any{"command": []any{"/definitely/missing/binary"}}}}}
	j, err := h.app.Jobs.Submit(core.WithPrincipal(context.Background(), admin), core.JobRequest{Action: core.ActionApply, Spec: &u, DryRun: true})
	if err != nil || j.Preflight == nil || len(j.Preflight.Warnings) != 1 || j.Preflight.Warnings[0].Code != core.WarnExecutableMissing {
		t.Fatalf("admin dry run %+v %v", j.Preflight, err)
	}
	op := core.Principal{Kind: core.PrincipalToken, ID: "op", Scopes: []core.Scope{core.ScopeOperate}}
	// A token cannot even plan an execution definition (SPEC-0012), so
	// it learns nothing about the file system either.
	j, err = h.app.Jobs.Submit(core.WithPrincipal(context.Background(), op), core.JobRequest{Action: core.ActionApply, Spec: &u, DryRun: true})
	if !core.IsCode(err, core.CodeForbiddenZone) || j != nil {
		t.Fatalf("operator dry run must not reveal file system facts: %+v %v", j, err)
	}
}

func TestStartPeriodKeepsSlowUnitStarting(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	h := start(t, home, "boot-1")
	u := fixtureUnit(t, "slow", true, nil)
	u.Spec.Health = &core.HealthSpec{Type: "cmd", Interval: core.Duration(200 * time.Millisecond), Failures: 1, OnUnhealthy: core.OnUnhealthyRestart,
		StartPeriod: core.Duration(2500 * time.Millisecond), Config: map[string]any{"command": []any{fixture(t, "check-file.sh"), home + "/never"}}}
	h.apply(u, false)
	st := h.waitStatus("slow", "starting", func(s core.Status) bool { return s.Health == core.HealthStarting })
	pid := st.PID
	if st.Sync != core.SyncConverging {
		t.Fatalf("starting unit should be converging: %+v", st)
	}
	time.Sleep(1200 * time.Millisecond)
	if v, _ := h.app.Units.Get(h.id("slow")); v.Status.PID != pid || v.Status.Health != core.HealthStarting {
		t.Fatalf("restarted or judged inside start_period: %+v", v.Status)
	}
	// After the grace period it is unhealthy and gets restarted.
	h.waitStatus("slow", "restarted after grace", func(s core.Status) bool { return s.PID != pid && s.PID != 0 })
}
