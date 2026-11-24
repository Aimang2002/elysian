package procfs

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// TestSignalGuards is the unit test for the kill guard: none of these calls
// may reach kill(2). If the guard were broken, kill(-1)/kill(0) would hit
// every process of the user, so the test only passes values the guard must
// reject and uses signal 0 as a further precaution.
func TestSignalGuards(t *testing.T) {
	for _, pid := range []int{-100, -1, 0, 1, os.Getpid()} {
		if err := SignalProcess(pid, 0); !errors.Is(err, ErrUnsafeSignal) {
			t.Errorf("SignalProcess(%d) = %v, want ErrUnsafeSignal", pid, err)
		}
	}
	for _, pgid := range []int{-100, -1, 0, 1, unix.Getpgrp(), os.Getpid()} {
		if err := SignalGroup(pgid, 0); !errors.Is(err, ErrUnsafeSignal) {
			t.Errorf("SignalGroup(%d) = %v, want ErrUnsafeSignal", pgid, err)
		}
	}
	if m, err := GroupMembers(1); m != nil || err != nil {
		t.Errorf("GroupMembers(1) = %v, %v", m, err)
	}
	if m, _ := GroupMembers(0); m != nil {
		t.Errorf("GroupMembers(0) = %v", m)
	}
}

func TestParseStatWithSpacesInComm(t *testing.T) {
	line := "1234 (my (odd) proc) S 1 1234 1234 0 -1 4194560 100 0 0 0 7 3 0 0 20 0 1 0 98765 1000000 250 18446744073709551615 0 0 0 0 0 0 0 0 0 0 0 0 17 0 0 0 0 0 0\n"
	s, err := parseStat([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	if s.PID != 1234 || s.Comm != "my (odd) proc" || s.State != 'S' || s.PPID != 1 || s.PGRP != 1234 || s.Session != 1234 ||
		s.UTime != 7 || s.STime != 3 || s.StartTime != 98765 || s.RSSPages != 250 {
		t.Fatalf("parsed %+v", s)
	}
	if _, err := parseStat([]byte("garbage")); err == nil {
		t.Fatal("parsed garbage")
	}
}

func TestOwnProcessAndGroupSignals(t *testing.T) {
	s, err := ReadStat(os.Getpid())
	if err != nil || s.PID != os.Getpid() || s.StartTime == 0 {
		t.Fatalf("own stat %+v %v", s, err)
	}
	if !SameProcess(os.Getpid(), s.StartTime) || SameProcess(os.Getpid(), s.StartTime+1) {
		t.Fatal("SameProcess")
	}
	// A child in its own session/group can be signalled as a group.
	cmd := exec.Command("sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	members, err := GroupMembers(pid)
	if err != nil || len(members) != 1 || members[0].PID != pid {
		t.Fatalf("members %+v %v", members, err)
	}
	if err := SignalGroup(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m, _ := GroupMembers(pid); len(m) == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if m, _ := GroupMembers(pid); len(m) != 0 {
		t.Fatalf("group still alive: %+v", m)
	}
	if err := SignalProcess(pid, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("signal dead pid: %v", err)
	}
}

func TestBootInfo(t *testing.T) {
	id, err := BootID()
	if err != nil || len(id) < 30 {
		t.Fatalf("boot id %q %v", id, err)
	}
	bt, err := BootTime()
	if err != nil || bt <= 0 || bt > time.Now().Unix() {
		t.Fatalf("boot time %d %v", bt, err)
	}
}

func TestParseSignal(t *testing.T) {
	for in, want := range map[string]syscall.Signal{"TERM": syscall.SIGTERM, "sigint": syscall.SIGINT, "KILL": syscall.SIGKILL} {
		if got, err := ParseSignal(in); err != nil || got != want {
			t.Errorf("ParseSignal(%q) = %v %v", in, got, err)
		}
	}
	if _, err := ParseSignal("STOP"); err == nil {
		t.Error("STOP accepted")
	}
	if SignalName(syscall.SIGTERM) != "TERM" {
		t.Error(SignalName(syscall.SIGTERM))
	}
}
