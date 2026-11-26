package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

func (h *harness) waitSettled(bootID string) *core.BootSession {
	h.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		b, err := h.app.State.GetBoot(context.Background(), bootID)
		if err == nil && !b.SettledAt.IsZero() {
			return b
		}
		time.Sleep(50 * time.Millisecond)
	}
	h.t.Fatalf("boot %s did not settle", bootID)
	return nil
}

func bootUnit(b *core.BootSession, name string) core.BootUnit {
	for _, u := range b.Units {
		if u.Unit.Name == name {
			return u
		}
	}
	return core.BootUnit{}
}

func (h *harness) bootJobs() []*core.Job {
	jobs, _ := h.app.State.ListJobs(context.Background(), core.JobQuery{Limit: 100})
	var out []*core.Job
	for _, j := range jobs {
		if j.Action == core.ActionBootStart {
			out = append(out, j)
		}
	}
	return out
}

func TestBootStartsEnabledUnitsInDependencyOrder(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	writeUnit(t, home, "db", processUnit(t, true, ""))
	writeUnit(t, home, "api", processUnit(t, true, "  depends_on: [db]\n"))
	writeUnit(t, home, "web", processUnit(t, true, "  depends_on: [api]\n"))
	writeUnit(t, home, "broken", "spec:\n  provider: process\n  enabled: true\n  auto_repair: false\n  process: {command: [/nonexistent/ops-test-binary]}\n")
	writeUnit(t, home, "needsbroken", processUnit(t, true, "  auto_repair: false\n  depends_on: [broken]\n"))
	writeUnit(t, home, "off", processUnit(t, false, ""))
	h := startFull(t, home, "boot-1", time.Second, 4*time.Second, false)

	b := h.waitSettled("boot-1")
	if b.Summary == nil || b.Summary.Total != 5 || b.Summary.Ready != 3 || b.Summary.NotReady != 2 {
		t.Fatalf("summary %+v units %+v", b.Summary, b.Units)
	}
	if u := bootUnit(b, "broken"); u.Outcome != "failed" || u.ReasonCode != core.BootStartFailed ||
		u.ReasonParams["cause"] != core.StartCauseExecutableMissing || u.ReasonParams["path"] != "/nonexistent/ops-test-binary" || u.ReasonParams["detail"] == "" {
		t.Fatalf("broken %+v", u)
	}
	if u := bootUnit(b, "needsbroken"); u.Outcome != "failed" || u.ReasonCode != core.BootDependencyFailed || u.ReasonParams["unit"] != "broken" {
		t.Fatalf("needsbroken %+v", u)
	}
	db, api, web := bootUnit(b, "db"), bootUnit(b, "api"), bootUnit(b, "web")
	if db.Outcome != "ready" || db.StartedAt.IsZero() || web.ReadyAt.Before(api.StartedAt) || api.StartedAt.Before(db.StartedAt) {
		t.Fatalf("order db %+v api %+v web %+v", db, api, web)
	}
	// Every unit the boot job started has its start time; the one it
	// skipped says why instead.
	for _, u := range b.Units {
		started := u.Unit.Name != "needsbroken"
		if started && (u.StartedAt.IsZero() || u.SkipCode != "") {
			t.Fatalf("%s: started by the boot job but %+v", u.Unit.Name, u)
		}
		if !started && (!u.StartedAt.IsZero() || u.SkipCode != core.SkipDependencyFailed) {
			t.Fatalf("%s: skipped but %+v", u.Unit.Name, u)
		}
	}
	if bootUnit(b, "off").Unit.Name != "" {
		t.Fatal("disabled unit was tracked")
	}
	jobs := h.bootJobs()
	if len(jobs) != 1 || len(b.JobIDs) != 1 || jobs[0].ID != b.JobIDs[0] {
		t.Fatalf("boot jobs %d, session %v", len(jobs), b.JobIDs)
	}
	j := jobs[0]
	layer := map[string]int{}
	for _, s := range j.Steps {
		layer[s.Unit.Name] = s.Layer
	}
	if layer["db"] != 0 || layer["api"] != 1 || layer["web"] != 2 || layer["needsbroken"] != 1 {
		t.Fatalf("layers %v", layer)
	}
	if j.State != core.JobFailed || j.Summary == nil || j.Summary.Failed != 1 || j.Summary.Skipped != 1 || j.Summary.Succeeded != 3 {
		t.Fatalf("boot job %s %+v", j.State, j.Summary)
	}

	// A manager restart after settling neither recomputes nor loses the
	// conclusion, and starts no second boot job.
	settledAt := b.SettledAt
	h.stop()
	h2 := startFull(t, home, "boot-1", time.Second, 4*time.Second, false)
	time.Sleep(500 * time.Millisecond)
	again, _ := h2.app.State.GetBoot(context.Background(), "boot-1")
	if !again.SettledAt.Equal(settledAt) || *again.Summary != *b.Summary {
		t.Fatalf("conclusion changed: %+v vs %+v", again.Summary, b.Summary)
	}
	if n := len(h2.bootJobs()); n != 1 {
		t.Fatalf("boot jobs after restart: %d", n)
	}
}

func TestBootResumesAfterManagerRestartMidBoot(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	marker := filepath.Join(home, "ready")
	health := fmt.Sprintf("  health:\n    type: cmd\n    command: [%s, %s]\n    interval: 200ms\n", fixture(t, "check-file.sh"), marker)
	writeUnit(t, home, "slow", processUnit(t, true, health))
	h := startFull(t, home, "boot-1", time.Second, time.Minute, false)
	h.waitStatus("slow", "running", func(s core.Status) bool { return s.Phase == core.PhaseRunning })
	h.stop()

	h2 := startFull(t, home, "boot-1", time.Second, time.Minute, false)
	b, _ := h2.app.State.GetBoot(context.Background(), "boot-1")
	if !b.SettledAt.IsZero() {
		t.Fatal("session settled before the unit was ready")
	}
	if len(b.JobIDs) != 2 {
		t.Fatalf("expected a second boot.start for the unit that is not up: %v", b.JobIDs)
	}
	_ = os.WriteFile(marker, nil, 0o644)
	settled := h2.waitSettled("boot-1")
	if settled.Summary == nil || settled.Summary.Ready != 1 || settled.Summary.NotReady != 0 {
		t.Fatalf("summary %+v", settled.Summary)
	}
}

func TestSimulatedBootOnlyInDevMode(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	writeUnit(t, home, "db", processUnit(t, true, ""))
	writeUnit(t, home, "api", processUnit(t, true, "  depends_on: [db]\n"))
	writeUnit(t, home, "once", fmt.Sprintf("spec:\n  provider: process\n  enabled: true\n  process: {type: oneshot, command: [/bin/sh, %s], env: {FIXTURE_EXIT_AFTER: \"1\"}}\n", fixture(t, "service.sh")))
	h := startFull(t, home, "boot-1", time.Second, 10*time.Second, true)
	h.waitSettled("boot-1")
	first := h.waitStatus("api", "running", func(s core.Status) bool { return s.Phase == core.PhaseRunning })

	s, err := h.app.Boot.Simulate(context.Background())
	if err != nil || !s.Simulated || len(s.JobIDs) != 1 {
		t.Fatalf("simulate %+v %v", s, err)
	}
	b := h.waitSettled(s.ID)
	// A completed oneshot runs again, as after a real boot.
	j, _ := h.app.Jobs.Get(context.Background(), s.JobIDs[0])
	ran := false
	for _, st := range j.Steps {
		if st.Unit.Name == "once" && st.State == core.StepSucceeded {
			ran = true
		}
	}
	if !ran {
		t.Fatalf("oneshot not started by the simulated boot: %+v", j.Steps)
	}
	if b.Summary.Ready != 3 {
		t.Fatalf("simulated summary %+v", b.Summary)
	}
	now := h.waitStatus("api", "running again", func(s core.Status) bool { return s.Phase == core.PhaseRunning })
	if now.PID == first.PID {
		t.Fatal("a simulated boot did not stop and start the unit")
	}
	latest, _ := h.app.State.LatestBoot(context.Background())
	if latest.ID != s.ID {
		t.Fatalf("latest boot %s", latest.ID)
	}
}

func TestResumedBootLeavesManuallyStoppedUnitsAlone(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	marker := filepath.Join(home, "never")
	health := fmt.Sprintf("  health:\n    type: cmd\n    command: [%s, %s]\n    interval: 200ms\n", fixture(t, "check-file.sh"), marker)
	writeUnit(t, home, "slow", processUnit(t, true, health))
	writeUnit(t, home, "paused", processUnit(t, true, health))
	h := startFull(t, home, "boot-1", time.Second, time.Minute, false)
	h.waitStatus("paused", "running", func(s core.Status) bool { return s.Phase == core.PhaseRunning })
	// Someone stops a unit by hand while the boot is still in progress.
	h.submit(core.ActionStop, "pause", "paused")
	h.stop()

	h2 := startFull(t, home, "boot-1", time.Second, time.Minute, false)
	b, _ := h2.app.State.GetBoot(context.Background(), "boot-1")
	if len(b.JobIDs) != 2 {
		t.Fatalf("jobs %v", b.JobIDs)
	}
	j, _ := h2.app.Jobs.Get(context.Background(), b.JobIDs[1])
	for _, s := range j.Steps {
		if s.Unit.Name == "paused" {
			t.Fatalf("the resumed boot.start targets a unit stopped by hand: %+v", j.Steps)
		}
	}
	time.Sleep(time.Second)
	if v, _ := h2.app.Units.Get(h2.id("paused")); v.Status.Phase == core.PhaseRunning || v.Status.Intent != core.IntentStopped {
		t.Fatalf("manual stop lost: %+v", v.Status)
	}
}

func TestBootReadinessOnlyCountsThisBoot(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	marker := filepath.Join(home, "slow-ready")
	_ = os.WriteFile(marker, nil, 0o644) // healthy during the first boot
	slowHealth := fmt.Sprintf("  health:\n    type: cmd\n    command: [%s, %s]\n    interval: 100ms\n    failures: 1\n    start_period: 30s\n", fixture(t, "check-file.sh"), marker)
	writeUnit(t, home, "slow", processUnit(t, true, slowHealth))
	writeUnit(t, home, "once", fmt.Sprintf("spec:\n  provider: process\n  enabled: true\n  process: {type: oneshot, command: [/bin/sh, %s], env: {FIXTURE_EXIT_AFTER: \"3\", FIXTURE_INTERVAL: \"0.2\"}}\n", fixture(t, "service.sh")))
	writeUnit(t, home, "crashy", fmt.Sprintf("spec:\n  provider: process\n  enabled: true\n  process:\n    command: [/bin/sh, %s]\n    env: {FIXTURE_EXIT_AFTER: \"1\", FIXTURE_EXIT_CODE: \"1\", FIXTURE_INTERVAL: \"0.05\"}\n    restart: {policy: on-failure, delay: 100ms, max_delay: 100ms}\n", fixture(t, "service.sh")))
	h := startFull(t, home, "boot-1", time.Second, 5*time.Second, true)
	h.waitSettled("boot-1")

	// In the simulated boot the previous run's state must not count: the
	// oneshot's old exit, slow's old "healthy".
	_ = os.Remove(marker)
	s, err := h.app.Boot.Simulate(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	_ = os.WriteFile(marker, nil, 0o644) // slow becomes healthy only now
	readyFrom := time.Now()
	b := h.waitSettled(s.ID)

	once, slow, crashy := bootUnit(b, "once"), bootUnit(b, "slow"), bootUnit(b, "crashy")
	v, _ := h.app.Units.Get(h.id("once"))
	if once.Outcome != "ready" || once.StartedAt.IsZero() || v.Status.Exit == nil ||
		v.Status.Exit.At.Before(once.StartedAt) || once.ReadyAt.Before(v.Status.Exit.At) {
		t.Fatalf("oneshot not judged on this boot's run: %+v exit %+v", once, v.Status.Exit)
	}
	if slow.Outcome != "ready" || slow.ReadyAt.Before(readyFrom) {
		t.Fatalf("health-checked unit ready before it was healthy: %+v (healthy from %v)", slow, readyFrom)
	}
	if crashy.Outcome != "failed" || crashy.ReasonCode != core.BootUnstable {
		t.Fatalf("crash-looping unit: %+v", crashy)
	}
}

func TestBootReportsStillStarting(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	health := fmt.Sprintf("  health:\n    type: cmd\n    command: [%s, %s]\n    interval: 100ms\n    failures: 1\n    start_period: 1m\n", fixture(t, "check-file.sh"), filepath.Join(home, "never"))
	writeUnit(t, home, "model", processUnit(t, true, health))
	h := startFull(t, home, "boot-1", time.Second, 2*time.Second, false)
	b := h.waitSettled("boot-1")
	if u := bootUnit(b, "model"); u.Outcome != "failed" || u.ReasonCode != core.BootStillStarting || b.Summary.Ready != 0 {
		t.Fatalf("unit inside its start_period at the timeout: %+v summary %+v", u, b.Summary)
	}
}
