package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/procfs"
)

// TestManagerKilledHardKeepsServiceAndReadopts is the end-to-end check of
// ADR-0006 with the real binary: SIGKILL the manager, start it again, and
// the supervised fixture keeps its pid and is reported as adopted.
func TestManagerKilledHardKeepsServiceAndReadopts(t *testing.T) {
	if testing.Short() {
		t.Skip("end-to-end test")
	}
	bin := buildElysian(t)
	home := t.TempDir()
	noRealDocker(t, home)
	fixture, err := filepath.Abs("../../testdata/fixtures/service.sh")
	if err != nil {
		t.Fatal(err)
	}
	unit := fmt.Sprintf(`apiVersion: ops/v1
kind: Unit
metadata: {name: keep, title: E2E fixture}
spec:
  provider: process
  enabled: true
  process:
    command: [/bin/sh, %s]
    env: {FIXTURE_INTERVAL: "0.5"}
    restart: {policy: on-failure, delay: 200ms}
    stop: {timeout: 2s}
`, fixture)
	if err := os.MkdirAll(filepath.Join(home, "units.d"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "units.d", "keep.yaml"), []byte(unit), 0o640); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { killRecorded(t, home) })

	m1 := startManager(t, bin, home, "m1")
	rec := waitRecord(t, home, "keep", func(r runRecord) bool { return r.State == "running" && r.Process != nil })
	pid, startTime := rec.Process.PID, rec.Process.StartTime
	m1.waitLog(t, "manager ready")

	// Kill the manager hard: no cleanup code of the manager runs.
	if err := m1.cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = m1.cmd.Wait()
	time.Sleep(300 * time.Millisecond)
	if !procfs.SameProcess(pid, startTime) {
		t.Fatal("the service died with the manager")
	}

	m2 := startManager(t, bin, home, "m2")
	m2.waitLog(t, fmt.Sprintf("unit=local/process/keep pid=%d", pid))
	m2.waitLog(t, fmt.Sprintf("unit=local/process/keep from=unknown to=running pid=%d adopted=true", pid))
	rec2 := waitRecord(t, home, "keep", func(r runRecord) bool { return r.State == "running" && r.Process != nil })
	if rec2.Process.PID != pid || rec2.Process.StartTime != startTime {
		t.Fatalf("record changed: %+v -> %+v", rec.Process, rec2.Process)
	}
	if st, err := procfs.ReadStat(pid); err != nil || st.PPID == m2.cmd.Process.Pid {
		t.Fatalf("service should not be a child of the new manager: %+v %v", st, err)
	}

	// A second manager on the same ELYSIAN_HOME is refused.
	second := exec.Command(bin, "serve")
	second.Env = append(os.Environ(), "ELYSIAN_HOME="+home, "ELYSIAN_LISTEN=127.0.0.1:0", forbidDocker, forbidSystemd, forbidNvidia)
	out, err := second.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "another manager is already running") {
		t.Fatalf("second manager: %v\n%s", err, out)
	}

	// A graceful stop of the manager leaves the service running too.
	if err := m2.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := m2.cmd.Wait(); err != nil {
		t.Fatalf("manager exit: %v\n%s", err, m2.log())
	}
	time.Sleep(300 * time.Millisecond)
	if !procfs.SameProcess(pid, startTime) {
		t.Fatal("the service died with a graceful manager shutdown")
	}
}

type runRecord struct {
	State   string `json:"state"`
	Process *struct {
		PID       int    `json:"pid"`
		PGID      int    `json:"pgid"`
		StartTime uint64 `json:"start_time"`
	} `json:"process"`
}

func readRecord(home, name string) (runRecord, bool) {
	var r runRecord
	b, err := os.ReadFile(filepath.Join(home, "run", name+".json"))
	if err != nil || json.Unmarshal(b, &r) != nil {
		return r, false
	}
	return r, true
}

func waitRecord(t *testing.T, home, name string, cond func(runRecord) bool) runRecord {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if r, ok := readRecord(home, name); ok && cond(r) {
			return r
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("run record %s never matched", name)
	return runRecord{}
}

// killRecorded kills the fixture process group recorded by the managers.
func killRecorded(t *testing.T, home string) { killRecordedName(home, "keep") }

func killRecordedName(home, name string) {
	if r, ok := readRecord(home, name); ok && r.Process != nil && r.Process.PGID > 1 {
		_ = procfs.SignalGroup(r.Process.PGID, syscall.SIGKILL)
	}
}

type manager struct {
	cmd     *exec.Cmd
	logPath string
}

func (m *manager) log() string {
	b, _ := os.ReadFile(m.logPath)
	return string(b)
}

func (m *manager) waitLog(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(m.log(), want) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("manager log never contained %q:\n%s", want, m.log())
}

func startManager(t *testing.T, bin, home, name string) *manager {
	t.Helper()
	logPath := filepath.Join(home, name+".log")
	f, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cmd := exec.Command(bin, "serve")
	cmd.Env = append(os.Environ(), "ELYSIAN_HOME="+home, "ELYSIAN_LOG_LEVEL=debug", "ELYSIAN_LISTEN=127.0.0.1:0", forbidDocker, forbidSystemd, forbidNvidia)
	cmd.Stdout, cmd.Stderr = f, f
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	m := &manager{cmd: cmd, logPath: logPath}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	return m
}

func buildElysian(t *testing.T) string {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		goBin = filepath.Join(runtime.GOROOT(), "bin", "go")
	}
	bin := filepath.Join(t.TempDir(), "elysian")
	cmd := exec.Command(goBin, "build", "-o", bin, ".")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("build elysian: %v\n%s", err, stderr.String())
	}
	return bin
}

// forbidDocker and forbidSystemd make the binary panic if it dials the
// real Docker socket or a real systemd bus.
const (
	forbidDocker  = "ELYSIAN_TEST_FORBID_DEFAULT_DOCKER=1"
	forbidSystemd = "ELYSIAN_TEST_FORBID_DEFAULT_SYSTEMD=1"
	// forbidNvidia makes it panic if it would run the nvidia-smi on the
	// PATH (SPEC-0008 3.6).
	forbidNvidia = "ELYSIAN_TEST_FORBID_DEFAULT_NVIDIA_SMI=1"
)

// noRealDocker points the docker provider of a test manager at a socket
// that does not exist (the provider connects as soon as it runs), and the
// systemd provider at buses that do not exist.
func noRealDocker(t *testing.T, home string) {
	t.Helper()
	fx, err := filepath.Abs("../../testdata/host/cloud")
	if err != nil {
		t.Fatal(err)
	}
	cfg := "providers:\n  docker:\n    socket: " + filepath.Join(home, "no-docker.sock") + "\n" +
		"  systemd:\n    user_bus: unix:path=" + filepath.Join(home, "no-user-bus") + "\n    system_bus: unix:path=" + filepath.Join(home, "no-system-bus") + "\n" +
		// The host sampler reads a fixture, never the machine (SPEC-0008 3.6).
		"host:\n    proc_root: " + filepath.Join(fx, "proc") + "\n    sys_root: " + filepath.Join(fx, "sys") + "\n" +
		"    statfs_file: " + filepath.Join(fx, "statfs") + "\n    nvidia_smi: " + filepath.Join(home, "no-nvidia-smi") + "\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
}
