package boot

import (
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

func TestReadiness(t *testing.T) {
	t0 := time.Date(2026, 11, 25, 3, 55, 14, 0, time.UTC) // the boot's start step
	at := func(d time.Duration) time.Time { return t0.Add(d) }
	zero := 0
	running := func(started time.Time, h core.Health) core.Status {
		return core.Status{Observation: core.Observation{Phase: core.PhaseRunning, PID: 10, StartedAt: started}, Health: h}
	}
	cases := []struct {
		name   string
		st     core.Status
		health bool
		since  time.Time
		now    time.Time
		ready  bool
		wait   time.Duration
		reason string
	}{
		{"health check still starting", running(at(10*time.Millisecond), core.HealthStarting), true, t0, at(41 * time.Millisecond), false, 0, core.BootStillStarting},
		{"health unknown right after start", running(at(10*time.Millisecond), core.HealthUnknown), true, t0, at(41 * time.Millisecond), false, 0, core.BootStillStarting},
		{"healthy instance of this boot", running(at(10*time.Millisecond), core.HealthHealthy), true, t0, at(20 * time.Second), true, 0, ""},
		{"healthy instance from before this boot", running(at(-time.Minute), core.HealthHealthy), true, t0, at(time.Second), false, 0, core.BootNotReady},
		{"unhealthy", running(at(10*time.Millisecond), core.HealthUnhealthy), true, t0, at(time.Minute), false, 0, core.BootNotReady},
		{"oneshot exit from the previous run", core.Status{Observation: core.Observation{Phase: core.PhaseExited, Completed: true,
			Exit: &core.ExitInfo{Reason: core.ExitCode, Code: &zero, At: at(-2 * time.Millisecond)}}}, false, t0, at(time.Millisecond), false, 0, core.BootNotReady},
		{"oneshot exit of this boot's run", core.Status{Observation: core.Observation{Phase: core.PhaseExited, Completed: true,
			Exit: &core.ExitInfo{Reason: core.ExitCode, Code: &zero, At: at(50 * time.Millisecond)}}}, false, t0, at(time.Second), true, 0, ""},
		{"oneshot still running", core.Status{Observation: core.Observation{Phase: core.PhaseRunning, RunsToCompletion: true, PID: 5,
			StartedAt: at(time.Millisecond)}, Health: core.HealthDisabled}, false, t0, at(time.Minute), false, 0, core.BootNotReady},
		{"oneshot done before a session that did not start it", core.Status{Observation: core.Observation{Phase: core.PhaseExited, Completed: true,
			Exit: &core.ExitInfo{Reason: core.ExitCode, Code: &zero, At: at(-time.Hour)}}}, false, time.Time{}, at(time.Second), true, 0, ""},
		{"daemon instance from before a simulated boot", running(at(-time.Minute), core.HealthDisabled), false, t0, at(time.Minute), false, 0, core.BootNotReady},
		{"no health check, inside the stability window", running(at(time.Second), core.HealthDisabled), false, t0, at(3 * time.Second), false, 8 * time.Second, core.BootUnstable},
		{"no health check, stable", running(at(time.Second), core.HealthDisabled), false, t0, at(11 * time.Second), true, 0, ""},
		{"crash looping (in backoff)", core.Status{Observation: core.Observation{Phase: core.PhaseBackoff, Restarts: 4}, Health: core.HealthDisabled}, false, t0, at(time.Minute), false, 0, core.BootUnstable},
		{"already running when a resumed session began", running(at(-time.Minute), core.HealthDisabled), false, time.Time{}, at(time.Second), true, 0, ""},
		{"docker unreachable at the timeout", core.Status{Observation: core.Observation{Phase: core.PhaseUnknown, ReasonCode: core.ReasonDockerUnavailable,
			ReasonParams: map[string]string{"detail": "connection refused"}}, Health: core.HealthDisabled}, false, t0, at(time.Minute), false, 0, core.BootProviderUnavailable},
		{"stopped", core.Status{Observation: core.Observation{Phase: core.PhaseStopped}, Health: core.HealthDisabled}, false, t0, at(time.Minute), false, 0, core.BootNotReady},
	}
	for _, c := range cases {
		ready, wait := readiness(c.st, c.health, c.since, c.now, 10*time.Second)
		if ready != c.ready || wait != c.wait {
			t.Errorf("%s: ready=%v wait=%v, want %v %v", c.name, ready, wait, c.ready, c.wait)
		}
		if !c.ready {
			if code, _ := notReadyReason(c.st, c.health, c.since); code != c.reason {
				t.Errorf("%s: reason %q, want %q", c.name, code, c.reason)
			}
		}
	}
}
