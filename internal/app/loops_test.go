package app

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/provider/systemd/systemdtest"
)

// syncBuffer is a log sink safe for concurrent writers.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// TestLoopsSurvivePanics (SPEC-0013 A6): every background loop gets a
// panic injected into its first run. The manager does not exit, each loop
// runs again after the backoff, each panic is logged, and the work the
// loops do still happens afterwards.
func TestLoopsSurvivePanics(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	f := systemdtest.Start(t)
	f.User.Add(systemdtest.Unit{Name: "web.service", ActiveState: "active", UnitFileState: "enabled", FragmentPath: f.UnitFile("web.service")})
	marker := filepath.Join(home, "healthy")
	_ = os.WriteFile(marker, nil, 0o600)
	health := fmt.Sprintf("  health:\n    type: cmd\n    command: [%s, %s]\n    interval: 200ms\n", fixture(t, "check-file.sh"), marker)
	writeUnit(t, home, "svc", processUnit(t, true, health))
	writeUnit(t, home, "web", sysdUnit("user", "web.service", true))

	logs := &syncBuffer{}
	loops := &core.Loops{MinBackoff: 20 * time.Millisecond, MaxBackoff: 200 * time.Millisecond,
		Fault: func(name string, run int) {
			if run == 1 {
				panic("injected fault in " + name)
			}
		}}
	h := startOpts(t, home, "boot-1", time.Second, 3*time.Second, false, func(c *config.Config) {
		c.Providers = map[string]config.ProviderConfig{
			"docker":  {Socket: filepath.Join(home, "no-docker.sock")},
			"systemd": {UserBus: f.User.Address(), SystemBus: f.System.Address(), Journalctl: f.Journalctl(), Timeout: core.Duration(2 * time.Second)},
		}
	}, func(o *Options) {
		o.Loops = loops
		o.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	})
	// The live host sampler runs only while someone subscribes.
	live, ok := h.app.Host.SubscribeLive(200 * time.Millisecond)
	if !ok {
		t.Fatal("no live host sampler")
	}
	defer live.Close()

	want := []string{"events.recorder", "storage.guard", "stats.sampler", "api.admission_log", "retention", "api.login_summaries",
		"host.sampler", "host.live", "jobs.approvals", "alerts", "alerts.access", "discovery",
		"discovery.systemd", "specs.watcher", "reconciler", "reconciler.watch.process", "reconciler.watch.systemd",
		"systemd.watch.user", "systemd.watch.system", "systemd.signals", "boot", "health", "process.rotate"}
	deadline := time.Now().Add(20 * time.Second)
	var missing []string
	for time.Now().Before(deadline) {
		missing = missing[:0]
		for _, n := range want {
			if st := loops.Stats(n); st.Panics < 1 || st.Runs < 2 {
				missing = append(missing, fmt.Sprintf("%s %+v", n, st))
			}
		}
		if len(missing) == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(missing) > 0 {
		t.Fatalf("loops that did not panic once and run again: %v", missing)
	}
	// Every loop that ran was hit (none escaped the supervisor).
	for _, n := range loops.Names() {
		if st := loops.Stats(n); st.Panics < 1 {
			t.Errorf("loop %s ran without the injected panic: %+v", n, st)
		}
	}
	select {
	case err := <-h.done:
		t.Fatalf("manager exited: %v", err)
	default:
	}
	out := logs.String()
	for _, n := range want {
		if !strings.Contains(out, `"loop":"`+n+`"`) {
			t.Errorf("no log line for the panic of %s", n)
		}
	}

	// The loops work after their restart: the process unit runs and its
	// health check reports (health, reconciler, process watcher), the
	// systemd unit is observed (systemd watchers and signals), a new unit
	// file is picked up (spec watcher), jobs run and their events are
	// recorded (recorder).
	h.waitStatus("svc", "healthy", func(s core.Status) bool { return s.Phase == core.PhaseRunning && s.Health == core.HealthHealthy })
	h.waitSysd("web", "running", 5*time.Second, func(s core.Status) bool { return s.Phase == core.PhaseRunning })
	f.User.SetState("web.service", "inactive")
	h.waitSysd("web", "stopped (signal)", 5*time.Second, func(s core.Status) bool { return s.Phase == core.PhaseStopped })
	_ = os.Remove(marker)
	h.waitStatus("svc", "unhealthy", func(s core.Status) bool { return s.Health == core.HealthUnhealthy })
	writeUnit(t, home, "late", processUnit(t, true, ""))
	h.waitStatus("late", "running", func(s core.Status) bool { return s.Phase == core.PhaseRunning })
	j := h.submit(core.ActionStop, "test", "late")
	if j.State != core.JobSucceeded {
		t.Fatalf("stop job: %+v", j)
	}
	deadline = time.Now().Add(10 * time.Second)
	for {
		evs, err := h.app.State.ListEvents(context.Background(), core.EventQuery{Types: []core.EventType{core.EventJobFinished}, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(evs, func(e core.Event) bool { return e.JobID == j.ID }) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the job's events were not recorded after the recorder's restart")
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case s, ok := <-live.C():
		if !ok || s.Values == nil {
			t.Fatal("no live sample after the live sampler's restart")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no live sample after the live sampler's restart")
	}
}
