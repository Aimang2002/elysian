package process

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/procfs"
)

func TestStartStop(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	ref := e.ref("svc", map[string]any{"FIXTURE_PRINT_ENV": "GREETING", "GREETING": "hi"}, nil)
	cleanupGroup(t, p, ref)
	ctx := context.Background()

	if err := p.Start(ctx, ref, core.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	o := waitObs(t, p, ref, "running", func(o core.Observation) bool { return o.Phase == core.PhaseRunning })
	if o.PID <= 1 || o.Adopted {
		t.Fatalf("observation %+v", o)
	}
	// Starting again is a no-op.
	if err := p.Start(ctx, ref, core.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	if o2, _ := p.Observe(ctx, ref); o2.PID != o.PID {
		t.Fatalf("second start changed pid %d -> %d", o.PID, o2.PID)
	}
	st, _ := procfs.ReadStat(o.PID)
	if st.Session != o.PID {
		t.Fatalf("not in its own session: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(e.home, "run", "svc.json")); err != nil {
		t.Fatalf("run record missing: %v", err)
	}
	waitLog(t, p, ref, "env GREETING=hi")
	waitLog(t, p, ref, "cwd="+e.home)

	if err := p.Stop(ctx, ref, core.StopOptions{}); err != nil {
		t.Fatal(err)
	}
	o = waitObs(t, p, ref, "stopped", func(o core.Observation) bool { return o.Phase == core.PhaseStopped })
	if !groupGone(o.PID) && o.PID != 0 {
		t.Fatal("group still alive")
	}
	if _, err := os.Stat(filepath.Join(e.home, "run", "svc.json")); !os.IsNotExist(err) {
		t.Fatalf("run record not removed: %v", err)
	}
	// Stopping again is a no-op.
	if err := p.Stop(ctx, ref, core.StopOptions{}); err != nil {
		t.Fatal(err)
	}
}

func waitLog(t *testing.T, p *Provider, ref core.Ref, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		s, err := p.Logs(context.Background(), ref, core.LogQuery{Tail: 1000})
		if err != nil {
			t.Fatal(err)
		}
		for {
			l, err := s.Next(context.Background())
			if err != nil {
				break
			}
			if strings.Contains(l.Text, want) {
				_ = s.Close()
				return
			}
		}
		_ = s.Close()
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("log line %q not found", want)
}

func TestCrashRestartsWithBackoff(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	ref := e.ref("crashy", map[string]any{"FIXTURE_EXIT_AFTER": "2", "FIXTURE_EXIT_CODE": "1"},
		map[string]any{"restart": map[string]any{"policy": "on-failure", "delay": "300ms", "max_delay": "600ms"}})
	cleanupGroup(t, p, ref)
	if err := p.Start(context.Background(), ref, core.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	first := waitObs(t, p, ref, "running", func(o core.Observation) bool { return o.Phase == core.PhaseRunning })
	b := waitObs(t, p, ref, "backoff", func(o core.Observation) bool { return o.Phase == core.PhaseBackoff })
	if b.NextRestartAt.IsZero() || b.Exit == nil || b.Exit.Code == nil || *b.Exit.Code != 1 {
		t.Fatalf("backoff observation %+v", b)
	}
	second := waitObs(t, p, ref, "restart", func(o core.Observation) bool { return o.Restarts >= 1 && o.Phase == core.PhaseRunning })
	if second.PID == first.PID {
		t.Fatal("pid did not change after restart")
	}
	third := waitObs(t, p, ref, "second restart", func(o core.Observation) bool { return o.Restarts >= 2 })
	_ = third
	// The delay doubled (300ms -> 600ms) and is capped.
	p.mu.Lock()
	u := p.units[ref.ID]
	p.mu.Unlock()
	u.mu.Lock()
	delay := u.delay
	u.mu.Unlock()
	if delay != 600*time.Millisecond {
		t.Fatalf("delay %v, want 600ms", delay)
	}
	if err := p.Stop(context.Background(), ref, core.StopOptions{}); err != nil {
		t.Fatal(err)
	}
	o := waitObs(t, p, ref, "stopped", func(o core.Observation) bool { return o.Phase == core.PhaseStopped })
	time.Sleep(800 * time.Millisecond)
	if o2, _ := p.Observe(context.Background(), ref); o2.Phase != core.PhaseStopped || o2.Restarts != o.Restarts {
		t.Fatalf("restarted after stop: %+v", o2)
	}
}

func TestOneshotIsNotRestarted(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	ref := e.ref("once", map[string]any{"FIXTURE_EXIT_AFTER": "1"}, map[string]any{"type": "oneshot"})
	cleanupGroup(t, p, ref)
	if err := p.Start(context.Background(), ref, core.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	o := waitObs(t, p, ref, "exited", func(o core.Observation) bool { return o.Phase == core.PhaseExited })
	if !o.Completed || !o.Exit.Success() || o.Restarts != 0 {
		t.Fatalf("oneshot observation %+v", o)
	}
	time.Sleep(500 * time.Millisecond)
	if o2, _ := p.Observe(context.Background(), ref); o2.Phase != core.PhaseExited || o2.Restarts != 0 {
		t.Fatalf("oneshot restarted: %+v", o2)
	}
}

func TestNeverPolicyFails(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	ref := e.ref("fails", map[string]any{"FIXTURE_EXIT_AFTER": "1", "FIXTURE_EXIT_CODE": "7"},
		map[string]any{"restart": map[string]any{"policy": "never"}})
	cleanupGroup(t, p, ref)
	_ = p.Start(context.Background(), ref, core.StartOptions{})
	o := waitObs(t, p, ref, "failed", func(o core.Observation) bool { return o.Phase == core.PhaseFailed })
	if o.Exit == nil || *o.Exit.Code != 7 || o.Completed {
		t.Fatalf("observation %+v", o)
	}
}

func TestStartFailureIsReported(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	ref := e.ref("broken", nil, map[string]any{"command": []any{"definitely-not-a-command"}})
	if err := p.Start(context.Background(), ref, core.StartOptions{}); err == nil {
		t.Fatal("start of a missing executable succeeded")
	}
	if o, _ := p.Observe(context.Background(), ref); o.Phase != core.PhaseFailed || !strings.Contains(o.Message, "not found") {
		t.Fatalf("observation %+v", o)
	}
}

// TestStartFailureReasons: each kind of start failure carries the
// start_failed reason with its cause; the raw error is only the detail.
func TestStartFailureReasons(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.sh")
	if err := os.WriteFile(plain, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, cause, path string
		spec              map[string]any
	}{
		{"nopath", core.StartCauseExecutableMissing, "definitely-not-a-command", map[string]any{"command": []any{"definitely-not-a-command"}}},
		{"noabs", core.StartCauseExecutableMissing, filepath.Join(dir, "gone"), map[string]any{"command": []any{filepath.Join(dir, "gone")}}},
		{"noexec", core.StartCauseNotExecutable, plain, map[string]any{"command": []any{plain}}},
		{"nodir", core.StartCauseWorkdirMissing, filepath.Join(dir, "nowhere"), map[string]any{"command": []any{"/bin/true"}, "cwd": filepath.Join(dir, "nowhere")}},
	} {
		ref := e.ref(tc.name, nil, tc.spec)
		if err := p.Start(context.Background(), ref, core.StartOptions{}); err == nil {
			t.Fatalf("%s: start succeeded", tc.name)
		}
		o, _ := p.Observe(context.Background(), ref)
		if o.ReasonCode != core.ReasonStartFailed || o.ReasonParams["cause"] != tc.cause || o.ReasonParams["path"] != tc.path || o.ReasonParams["detail"] == "" {
			t.Errorf("%s: reason %q %v", tc.name, o.ReasonCode, o.ReasonParams)
		}
		_ = p.Stop(context.Background(), ref, core.StopOptions{})
		if o, _ := p.Observe(context.Background(), ref); o.ReasonCode != "" {
			t.Errorf("%s: reason kept after stop: %q", tc.name, o.ReasonCode)
		}
	}
}

func readPid(t *testing.T, path string) int {
	t.Helper()
	var pid int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil {
			if v, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && v > 1 {
				return v
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no pid in %s", path)
	return pid
}

func TestStopCleansUpWholeTree(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	pidfile := filepath.Join(e.home, "child.pid")
	ref := e.ref("tree", map[string]any{"FIXTURE_CHILD_PIDFILE": pidfile, "FIXTURE_IGNORE_TERM": "1"},
		map[string]any{"stop": map[string]any{"timeout": "300ms"}})
	cleanupGroup(t, p, ref)
	if err := p.Start(context.Background(), ref, core.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	o := waitObs(t, p, ref, "running", func(o core.Observation) bool { return o.Phase == core.PhaseRunning })
	child := readPid(t, pidfile)
	childStat, err := procfs.ReadStat(child)
	if err != nil || childStat.PGRP != o.PID {
		t.Fatalf("child %d not in the group: %+v %v", child, childStat, err)
	}
	start := time.Now()
	if err := p.Stop(context.Background(), ref, core.StopOptions{}); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < 300*time.Millisecond {
		t.Fatal("KILL escalation happened before the grace period")
	}
	if !groupGone(o.PID) {
		t.Fatal("process group still alive after stop")
	}
	if procfs.SameProcess(child, childStat.StartTime) {
		t.Fatalf("child %d survived the stop", child)
	}
}

func TestReadoptAfterManagerRestart(t *testing.T) {
	e := newEnv(t)
	p1 := e.provider()
	ref := e.ref("keep", nil, nil)
	cleanupGroup(t, p1, ref)
	if err := p1.Start(context.Background(), ref, core.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	o1 := waitObs(t, p1, ref, "running", func(o core.Observation) bool { return o.Phase == core.PhaseRunning })
	// The "manager" goes away without stopping anything.
	p1.Close()

	p2 := e.provider()
	cleanupGroup(t, p2, ref)
	o2, err := p2.Adopt(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if o2.Phase != core.PhaseRunning || !o2.Adopted || o2.PID != o1.PID {
		t.Fatalf("after re-adoption %+v (before pid %d)", o2, o1.PID)
	}
	// The adopted process can be stopped and its exit is noticed.
	if err := p2.Stop(context.Background(), ref, core.StopOptions{}); err != nil {
		t.Fatal(err)
	}
	if !groupGone(o1.PID) {
		t.Fatal("adopted group still alive")
	}
}

func TestAdoptedCrashUsesRestartPolicyWithUnknownExit(t *testing.T) {
	e := newEnv(t)
	p1 := e.provider()
	ref := e.ref("dies", nil, map[string]any{"restart": map[string]any{"policy": "on-failure", "delay": "100ms"}})
	cleanupGroup(t, p1, ref)
	_ = p1.Start(context.Background(), ref, core.StartOptions{})
	o1 := waitObs(t, p1, ref, "running", func(o core.Observation) bool { return o.Phase == core.PhaseRunning })

	p2 := e.provider()
	cleanupGroup(t, p2, ref)
	if _, err := p2.Adopt(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
	p1.Close()
	// The process dies while only the adopting provider watches it.
	if err := procfs.SignalGroup(o1.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	o := waitObs(t, p2, ref, "restarted", func(o core.Observation) bool {
		return o.Phase == core.PhaseRunning && o.PID != o1.PID
	})
	if o.Restarts != 1 || o.Exit != nil {
		t.Fatalf("observation %+v", o)
	}
}

func TestDeadWhileManagerDownIsUnknownExit(t *testing.T) {
	e := newEnv(t)
	p1 := e.provider()
	ref := e.ref("gone", nil, map[string]any{"restart": map[string]any{"policy": "never"}})
	cleanupGroup(t, p1, ref)
	_ = p1.Start(context.Background(), ref, core.StartOptions{})
	o1 := waitObs(t, p1, ref, "running", func(o core.Observation) bool { return o.Phase == core.PhaseRunning })
	p1.Close()
	_ = procfs.SignalGroup(o1.PID, syscall.SIGKILL)
	deadline := time.Now().Add(5 * time.Second)
	for !groupGone(o1.PID) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)

	p2 := e.provider()
	o, err := p2.Adopt(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if o.Phase != core.PhaseFailed || o.Exit == nil || o.Exit.Reason != core.ExitUnknown || o.Exit.Code != nil {
		t.Fatalf("observation %+v", o)
	}
}

// startForeign starts a fixture outside the provider (a stand-in for an
// unrelated process that happens to own a recycled pid).
func startForeign(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("/bin/sh", fixturePath(t))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = procfs.SignalGroup(cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	})
	return cmd
}

func writeRecord(t *testing.T, e *env, name string, rec stateRecord) {
	t.Helper()
	_ = os.MkdirAll(filepath.Join(e.home, "run"), 0o750)
	b, _ := json.Marshal(rec)
	if err := os.WriteFile(filepath.Join(e.home, "run", name+".json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPidReuseIsDetected(t *testing.T) {
	e := newEnv(t)
	foreign := startForeign(t)
	pid := foreign.Process.Pid
	st, err := procfs.ReadStat(pid)
	if err != nil {
		t.Fatal(err)
	}
	boot, _ := procfs.BootID()
	ref := e.ref("reuse", nil, map[string]any{"restart": map[string]any{"policy": "never"}})
	writeRecord(t, e, "reuse", stateRecord{
		Unit: ref.ID.String(), State: core.PhaseRunning, BootID: boot,
		Process: &runnerRecord{Runner: "native", PID: pid, PGID: pid, StartTime: st.StartTime + 1, BootID: boot},
	})
	p := e.provider()
	o, err := p.Adopt(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if o.Phase == core.PhaseRunning || o.Adopted || o.PID == pid {
		t.Fatalf("adopted a recycled pid: %+v", o)
	}
	if o.Exit == nil || o.Exit.Reason != core.ExitUnknown {
		t.Fatalf("exit %+v", o.Exit)
	}
	// Stopping the unit must not touch the foreign process.
	if err := p.Stop(context.Background(), ref, core.StopOptions{}); err != nil {
		t.Fatal(err)
	}
	if !procfs.SameProcess(pid, st.StartTime) {
		t.Fatal("the foreign process was signalled")
	}
}

func TestRecordFromPreviousBootIsIgnored(t *testing.T) {
	e := newEnv(t)
	foreign := startForeign(t)
	pid := foreign.Process.Pid
	st, _ := procfs.ReadStat(pid)
	ref := e.ref("oldboot", nil, nil)
	writeRecord(t, e, "oldboot", stateRecord{
		Unit: ref.ID.String(), State: core.PhaseRunning, BootID: "previous-boot",
		Process: &runnerRecord{Runner: "native", PID: pid, PGID: pid, StartTime: st.StartTime, BootID: "previous-boot"},
	})
	p := e.provider()
	o, err := p.Adopt(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if o.Phase != core.PhaseStopped {
		t.Fatalf("observation %+v", o)
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(e.home, "run", "oldboot.json")); !os.IsNotExist(err) {
		t.Fatalf("stale record kept: %v", err)
	}
	if !procfs.SameProcess(pid, st.StartTime) {
		t.Fatal("the foreign process was signalled")
	}
}

func TestLogRotationAndFollow(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	ref := e.ref("chatty", map[string]any{"FIXTURE_INTERVAL": "0.01"},
		map[string]any{"logs": map[string]any{"max_size": "2KB", "keep": 2}})
	cleanupGroup(t, p, ref)
	if err := p.Start(context.Background(), ref, core.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := p.Logs(ctx, ref, core.LogQuery{Tail: 1, Follow: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	logPath := filepath.Join(e.home, "logs", "chatty.log")
	last := 0
	rotations := 0
	var lastCopy string
	for rotations < 2 {
		l, err := s.Next(ctx)
		if err != nil {
			t.Fatalf("follow ended: %v (rotations seen %d, last tick %d)", err, rotations, last)
		}
		var n int
		if _, err := fmt.Sscanf(l.Text, "tick %d", &n); err != nil {
			continue
		}
		if last != 0 && n != last+1 {
			// Copy-truncate can lose a write that lands between the rotation's
			// last size check and the truncation (documented on
			// RotateIfLarger); that line is then in no file. A line that is on
			// disk but was not delivered is a follower bug.
			for m := last + 1; m < n; m++ {
				for _, f := range []string{logPath, logPath + ".1", logPath + ".2"} {
					if b, err := os.ReadFile(f); err == nil && bytes.Contains(b, []byte(fmt.Sprintf("tick %d\n", m))) {
						t.Fatalf("tick %d followed tick %d, but tick %d is in %s: the follower lost it", n, last, m, f)
					}
				}
			}
			t.Logf("tick %d followed tick %d: lost by the copy-truncate window, in no file", n, last)
		}
		last = n
		if b, err := os.ReadFile(logPath + ".1"); err == nil && string(b) != lastCopy {
			lastCopy = string(b)
			rotations++
		}
	}
	if _, err := os.Stat(logPath + ".3"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("more copies kept than configured")
	}
	_ = p.Stop(context.Background(), ref, core.StopOptions{})
}

func TestStatsAndWatch(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	ref := e.ref("stats", nil, nil)
	cleanupGroup(t, p, ref)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := make(chan core.Observation, 100)
	go func() { _ = p.Watch(ctx, sink) }()
	if err := p.Start(context.Background(), ref, core.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	select {
	case o := <-sink:
		if o.ID != ref.ID {
			t.Fatalf("watch delivered %+v", o)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watch delivered nothing")
	}
	waitObs(t, p, ref, "running", func(o core.Observation) bool { return o.Phase == core.PhaseRunning })
	s1, err := p.Stats(context.Background(), ref)
	if err != nil || s1.Processes < 1 || s1.RSSBytes == 0 {
		t.Fatalf("stats %+v %v", s1, err)
	}
	time.Sleep(100 * time.Millisecond)
	s2, _ := p.Stats(context.Background(), ref)
	if s2.CPUPercent < 0 || s2.CPUSeconds < s1.CPUSeconds {
		t.Fatalf("stats %+v", s2)
	}
	_ = p.Stop(context.Background(), ref, core.StopOptions{})
}

func TestRuntimePresets(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	// A fake virtual environment whose python is the repo fixture.
	venv := filepath.Join(e.home, "env")
	if err := os.MkdirAll(filepath.Join(venv, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fixturePath(t), filepath.Join(venv, "bin", "python")); err != nil {
		t.Fatal(err)
	}
	ref := e.ref("venv", map[string]any{"FIXTURE_PRINT_ENV": "VIRTUAL_ENV"}, map[string]any{
		"command": []any{"python"},
		"runtime": map[string]any{"type": "python-venv", "path": "env"},
	})
	cleanupGroup(t, p, ref)
	if err := p.Start(context.Background(), ref, core.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	waitLog(t, p, ref, "env VIRTUAL_ENV="+venv)
	_ = p.Stop(context.Background(), ref, core.StopOptions{})

	// shell-login with HOME pointed at the temp dir so no real profile runs.
	ref2 := e.ref("login", map[string]any{"FIXTURE_PRINT_ENV": "SHLVL", "HOME": e.home}, map[string]any{
		"runtime": map[string]any{"type": "shell-login", "shell": "/bin/bash"},
	})
	cleanupGroup(t, p, ref2)
	if err := p.Start(context.Background(), ref2, core.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	waitLog(t, p, ref2, "tick 1")
	o, _ := p.Observe(context.Background(), ref2)
	if st, err := procfs.ReadStat(o.PID); err != nil || st.Comm != "sh" {
		t.Fatalf("login shell did not exec the command: %+v %v", st, err)
	}
	_ = p.Stop(context.Background(), ref2, core.StopOptions{})
}

func TestValidateRejectsUnknownRunnerAndRuntime(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	err := p.Validate(raw(map[string]any{"command": []any{"x"}, "runner": "systemd-run", "runtime": map[string]any{"type": "conda"}}))
	if err == nil || !strings.Contains(err.Error(), "process.runner") || !strings.Contains(err.Error(), "process.runtime.type") {
		t.Fatalf("validate: %v", err)
	}
	err = p.Validate(raw(map[string]any{"command": []any{"x"}, "runtime": map[string]any{"type": "python-venv"}}))
	if err == nil || !strings.Contains(err.Error(), "process.runtime.path") {
		t.Fatalf("validate: %v", err)
	}
	if len(p.Schema()) == 0 || !json.Valid(p.Schema()) {
		t.Fatal("schema is not valid JSON")
	}
}
