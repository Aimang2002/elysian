package systemdtest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// The fake's replacements for systemctl and systemd-run: a shell script
// that records the invocation instead of touching the real systemd. The
// restore timer therefore never runs a real command, and the test can see
// exactly what was asked for.

const (
	restoreLogName = "restore.calls"
	// scriptName is the same script for both binaries; $0 says which one.
	scriptName = "fake-systemctl"
)

var restoreMu sync.Mutex

func (f *Fake) restoreLog() string { return filepath.Join(f.Dir, restoreLogName) }

// Systemctl and SystemdRun are the fake binaries to configure in the
// provider (Options.Systemctl / Options.SystemdRun).
func (f *Fake) Systemctl() string  { return filepath.Join(f.Dir, scriptName) }
func (f *Fake) SystemdRun() string { return filepath.Join(f.Dir, scriptName) }

// writeRestoreScript creates the recording script once per fake.
func (f *Fake) writeRestoreScript() error {
	path := f.Systemctl()
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	body := "#!/bin/sh\n" +
		"printf '%s %s\\n' \"$(basename \"$0\")\" \"$*\" >> '" + f.restoreLog() + "'\n" +
		"exit 0\n"
	return os.WriteFile(path, []byte(body), 0o755)
}

// RestoreCalls returns the recorded systemctl/systemd-run invocations.
func (f *Fake) RestoreCalls() []string {
	restoreMu.Lock()
	defer restoreMu.Unlock()
	data, err := os.ReadFile(f.restoreLog())
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// RestoreTimers lists the transient timers the panel scheduled, as
// "name unit delay" tuples parsed from the recorded systemd-run calls.
func (f *Fake) RestoreTimers() []RestoreTimer {
	var out []RestoreTimer
	for _, call := range f.RestoreCalls() {
		if !strings.HasPrefix(call, "fake-systemctl --user --on-active=") {
			continue
		}
		fields := strings.Fields(call)
		var t RestoreTimer
		for _, fld := range fields {
			switch {
			case strings.HasPrefix(fld, "--on-active="):
				t.Delay = strings.TrimPrefix(fld, "--on-active=")
			case strings.HasPrefix(fld, "--unit="):
				t.Name = strings.TrimPrefix(fld, "--unit=")
			case strings.HasPrefix(fld, "fake-systemctl") || fld == "--user" || fld == "start":
			default:
				t.Unit = fld
			}
		}
		if t.Name != "" {
			out = append(out, t)
		}
	}
	return out
}

// RestoreTimer is one scheduled automatic restore.
type RestoreTimer struct {
	Name  string // transient timer name, e.g. ops-restore-frpc
	Delay string // --on-active value, e.g. 600s
	Unit  string // the unit the timer starts
}

// String makes failures readable.
func (t RestoreTimer) String() string { return fmt.Sprintf("%s %s %s", t.Name, t.Delay, t.Unit) }

// FireRestore plays the part of the transient timer: systemd starts the
// unit on its own, with no panel involved. It is the fake's proof that the
// restore does not depend on the panel process.
func (f *Fake) FireRestore(timer RestoreTimer) error {
	for _, t := range f.RestoreTimers() {
		if t.Name == timer.Name {
			return f.User.SetState(t.Unit, "active")
		}
	}
	return fmt.Errorf("no timer %s", timer.Name)
}
