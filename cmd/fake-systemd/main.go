// Command fake-systemd serves a fake systemd for development: the user
// and system managers' D-Bus subset the systemd provider uses, each on a
// private dbus-daemon in DIR, a seeded set of demo units, a fake
// journalctl and a control socket to change state at runtime. It never
// talks to the real systemd or the real session and system buses.
//
//	fake-systemd serve [-dir .dev/fake-systemd] [-unit-dir DIR] [-tick 3s] [-no-seed]
//	fake-systemd ctl [-dir .dev/fake-systemd] <command> [args...]
//
// serve creates DIR/user.sock and DIR/system.sock (the buses),
// DIR/fake-systemd.ctl (control), DIR/journalctl (a symlink to this
// binary that acts as journalctl) and DIR/cgroup (cgroup files of the
// running units). Point the provider at them with providers.systemd
// user_bus, system_bus, journalctl and cgroup_root.
//
// Control commands (unit names are user units; "system:NAME" for system
// units; see docs/guides/development.md):
//
//	list                              units and their state
//	create NAME [--state active|inactive|failed] [--boot enabled|disabled]
//	       [--restart R] [--exec "CMD ARGS"] [--fragment PATH]
//	remove NAME                       the unit file is gone (unit not found)
//	state NAME active|inactive|failed|activating|deactivating
//	fail NAME [CODE]                  the unit fails with CODE
//	fail-start NAME                   the next start job fails
//	flap NAME on|off                  restart loop (NRestarts rises)
//	boot NAME enabled|disabled        systemctl enable/disable from outside
//	bus user|system down|up           the bus goes away / comes back
//	log NAME [PRIORITY] TEXT...       append a journal record
//	logs-fail user|system off|error|permission|hint
//	calls                             method calls received, and violations
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Aimang2002/operations/internal/provider/systemd/systemdtest"
)

func main() {
	// Invoked through DIR/journalctl: act as journalctl.
	systemdtest.MaybeJournalctl()
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "serve":
		os.Exit(serve(os.Args[2:]))
	case "ctl":
		os.Exit(ctl(os.Args[2:]))
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: fake-systemd serve [-dir D] [-unit-dir U] [-tick 3s] [-no-seed] | fake-systemd ctl [-dir D] <command> [args]")
	fmt.Fprintln(os.Stderr, "commands: list, create, remove, state, fail, fail-start, flap, boot, bus, log, logs-fail, calls")
	os.Exit(2)
}

func serve(args []string) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	dir := fs.String("dir", ".dev/fake-systemd", "directory for the buses, the control socket and the fake journalctl")
	home, _ := os.UserHomeDir()
	unitDir := fs.String("unit-dir", filepath.Join(home, ".config", "systemd", "user"), "user unit directory the demo units claim to live in (nothing is written there)")
	tick := fs.Duration("tick", 3*time.Second, "how often running units log, flapping units restart and cgroup files change")
	noSeed := fs.Bool("no-seed", false, "start without the demo units")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake-systemd:", err)
		return 1
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "fake-systemd:", err)
		return 1
	}
	f, err := systemdtest.NewFake(abs, *unitDir, true)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake-systemd:", err)
		return 1
	}
	defer f.Close()
	report := func(msg string) { fmt.Fprintln(os.Stderr, "VIOLATION:", msg) }
	for _, s := range []*systemdtest.Server{f.User, f.System} {
		s.OnViolation(report)
		s.SetJobDelay(300 * time.Millisecond)
		s.SetCgroupRoot(f.CgroupDir())
	}
	if exe, err := os.Executable(); err == nil {
		_ = os.Remove(f.Journalctl())
		if err := os.Symlink(exe, f.Journalctl()); err != nil {
			fmt.Fprintln(os.Stderr, "fake-systemd: journalctl symlink:", err)
		}
	}
	if !*noSeed {
		f.Seed()
	}
	f.Tick()
	fmt.Printf("fake-systemd: user bus %s, system bus %s, control %s, journalctl %s, cgroups %s\n",
		f.User.Address(), f.System.Address(), filepath.Join(abs, systemdtest.ControlName), f.Journalctl(), f.CgroupDir())
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	t := time.NewTicker(*tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return 0
		case <-t.C:
			f.Tick()
		}
	}
}

func ctl(args []string) int {
	fs := flag.NewFlagSet("ctl", flag.ContinueOnError)
	dir := fs.String("dir", ".dev/fake-systemd", "the serve directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		usage()
	}
	sock := filepath.Join(*dir, systemdtest.ControlName)
	hc := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}}}
	body, _ := json.Marshal(map[string]any{"cmd": fs.Arg(0), "args": fs.Args()[1:]})
	resp, err := hc.Post("http://fake-systemd/ctl", "application/json", bytes.NewReader(body))
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake-systemd ctl:", err)
		return 1
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		fmt.Fprint(os.Stderr, "fake-systemd ctl: ", string(out))
		return 1
	}
	fmt.Print(string(out))
	return 0
}
