package native

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/procfs"
	"github.com/Aimang2002/operations/internal/provider/process/runner"
)

func fixture(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs("../../../../../testdata/fixtures/service.sh")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// killGroupOnCleanup makes sure a test never leaves its fixture behind.
func killGroupOnCleanup(t *testing.T, inst runner.Instance) {
	t.Cleanup(func() {
		pg := inst.Record().PGID
		if pg > 1 {
			_ = procfs.SignalGroup(pg, syscall.SIGKILL)
		}
		select {
		case <-inst.Done():
		case <-time.After(5 * time.Second):
		}
		inst.Release()
	})
}

func start(t *testing.T, r *Runner, env ...string) (runner.Instance, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "svc.log")
	inst, err := r.Start(context.Background(), runner.StartRequest{
		Unit:    core.UnitID{Node: "local", Provider: "process", Name: "t"},
		Command: []string{"/bin/sh", fixture(t)},
		Env:     append([]string{"PATH=/usr/bin:/bin"}, env...),
		Dir:     dir,
		LogPath: log,
	})
	if err != nil {
		t.Fatal(err)
	}
	killGroupOnCleanup(t, inst)
	return inst, log
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestStartWritesLogAndOwnSession(t *testing.T) {
	r := New(core.SystemClock{})
	inst, log := start(t, r, "FIXTURE_PRINT_ENV=GREETING", "GREETING=hello")
	rec := inst.Record()
	st, err := procfs.ReadStat(rec.PID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Session != rec.PID || st.PGRP != rec.PID || rec.PGID != rec.PID || rec.StartTime != st.StartTime {
		t.Fatalf("not a session leader: %+v rec %+v", st, rec)
	}
	waitFor(t, "log output", func() bool {
		b, _ := os.ReadFile(log)
		return strings.Contains(string(b), "env GREETING=hello") && strings.Contains(string(b), "tick 2")
	})
	if err := inst.Signal(syscall.SIGTERM, true); err != nil {
		t.Fatal(err)
	}
	<-inst.Done()
	if e := inst.Exit(); e.Reason != core.ExitSignaled || e.Signal != "TERM" {
		t.Fatalf("exit %+v", e)
	}
}

func TestExitCode(t *testing.T) {
	r := New(core.SystemClock{})
	inst, _ := start(t, r, "FIXTURE_EXIT_AFTER=2", "FIXTURE_EXIT_CODE=3")
	select {
	case <-inst.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("fixture did not exit")
	}
	if e := inst.Exit(); e.Reason != core.ExitCode || e.Code == nil || *e.Code != 3 {
		t.Fatalf("exit %+v", e)
	}
	if err := inst.Signal(syscall.SIGTERM, false); !errors.Is(err, procfs.ErrNotFound) {
		t.Fatalf("signal after exit: %v", err)
	}
}

func testAdopt(t *testing.T, opts ...Option) {
	r := New(core.SystemClock{}, append(opts, WithPollInterval(50*time.Millisecond))...)
	orig, _ := start(t, r)
	rec := orig.Record()
	inst, err := r.Adopt(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Release()
	if !inst.Adopted() || inst.Record().PID != rec.PID {
		t.Fatalf("adopted %+v", inst.Record())
	}
	if err := inst.Signal(syscall.SIGTERM, false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-inst.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("exit of adopted process not detected")
	}
	if e := inst.Exit(); e.Reason != core.ExitUnknown || e.Code != nil {
		t.Fatalf("adopted exit should be unknown: %+v", e)
	}
}

func TestAdoptWithPidfd(t *testing.T)       { testAdopt(t) }
func TestAdoptWithProcPolling(t *testing.T) { testAdopt(t, WithoutPidfd()) }

func TestAdoptRejectsReusedPidAndOtherBoot(t *testing.T) {
	r := New(core.SystemClock{})
	orig, _ := start(t, r)
	rec := orig.Record()

	reused := rec
	reused.StartTime = rec.StartTime + 12345
	if _, err := r.Adopt(context.Background(), reused); !errors.Is(err, runner.ErrGone) {
		t.Fatalf("pid reuse not detected: %v", err)
	}
	otherBoot := rec
	otherBoot.BootID = "00000000-0000-0000-0000-000000000000"
	if _, err := r.Adopt(context.Background(), otherBoot); !errors.Is(err, runner.ErrGone) {
		t.Fatalf("other boot not detected: %v", err)
	}
	for _, bad := range []int{0, 1, -1} {
		rr := rec
		rr.PID, rr.PGID = bad, bad
		if _, err := r.Adopt(context.Background(), rr); !errors.Is(err, runner.ErrGone) {
			t.Fatalf("pid %d accepted: %v", bad, err)
		}
	}
	// The original must not have been touched by the rejected adoptions.
	if !procfs.SameProcess(rec.PID, rec.StartTime) {
		t.Fatal("fixture died")
	}
}

func TestGroupSignalReachesChildren(t *testing.T) {
	r := New(core.SystemClock{})
	pidfile := filepath.Join(t.TempDir(), "child.pid")
	inst, _ := start(t, r, "FIXTURE_CHILD_PIDFILE="+pidfile)
	var child int
	waitFor(t, "child pid", func() bool {
		b, err := os.ReadFile(pidfile)
		if err != nil {
			return false
		}
		_, err = fmtSscan(strings.TrimSpace(string(b)), &child)
		return err == nil && child > 1
	})
	if !inst.GroupAlive() {
		t.Fatal("group not alive")
	}
	// The child ignores TERM: only KILL to the group ends it.
	_ = inst.Signal(syscall.SIGTERM, true)
	<-inst.Done()
	time.Sleep(200 * time.Millisecond)
	if !inst.GroupAlive() {
		t.Fatal("TERM-ignoring child should still be alive")
	}
	if err := inst.Signal(syscall.SIGKILL, true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "group gone", func() bool { return !inst.GroupAlive() })
	if _, err := procfs.ReadStat(child); err == nil {
		st, _ := procfs.ReadStat(child)
		if !st.Zombie() {
			t.Fatalf("child %d survived", child)
		}
	}
}
