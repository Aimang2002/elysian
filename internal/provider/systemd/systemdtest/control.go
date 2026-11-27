package systemdtest

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Fake is a fake systemd with a user and (optionally) a system manager,
// each on its own private bus, plus the control socket that the
// fake-systemd tool and the fake journalctl talk to.
type Fake struct {
	Dir    string
	User   *Server
	System *Server
	// UnitDir is the user unit directory the fragment paths of user units
	// are under (the provider's Options.UserUnitDir).
	UnitDir string

	ln  net.Listener
	srv *http.Server
}

// NewFake starts the buses and managers in dir (an existing, short path)
// and serves the control socket dir/ControlName. withSystem adds the
// system manager.
func NewFake(dir, unitDir string, withSystem bool) (*Fake, error) {
	f := &Fake{Dir: dir, UnitDir: unitDir}
	ud, err := StartDaemon(filepath.Join(dir, "user.sock"))
	if err != nil {
		return nil, err
	}
	if f.User, err = New(ScopeUser, ud); err != nil {
		ud.Stop()
		return nil, err
	}
	if withSystem {
		sd, err := StartDaemon(filepath.Join(dir, "system.sock"))
		if err != nil {
			f.Close()
			return nil, err
		}
		if f.System, err = New(ScopeSystem, sd); err != nil {
			sd.Stop()
			f.Close()
			return nil, err
		}
	}
	if err := f.writeRestoreScript(); err != nil {
		f.Close()
		return nil, err
	}
	ctl := filepath.Join(dir, ControlName)
	_ = os.Remove(ctl)
	if f.ln, err = net.Listen("unix", ctl); err != nil {
		f.Close()
		return nil, err
	}
	f.srv = &http.Server{Handler: http.HandlerFunc(f.handle), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = f.srv.Serve(f.ln) }()
	return f, nil
}

// Start creates a Fake for a test (both scopes) in a short temporary
// directory, with a fake journalctl symlink to the test binary (the test
// binary must call MaybeJournalctl from TestMain). Everything is stopped
// at the end of the test.
func Start(t testing.TB) *Fake { return StartIn(t, "") }

// StartIn is Start with the user unit directory the fake's user units
// claim to be in ("" = a directory inside the fake's own; nothing is ever
// written there). Tests of the assembled manager pass the real
// ~/.config/systemd/user, which the provider uses by default.
func StartIn(t testing.TB, unitDir string) *Fake {
	t.Helper()
	dir, err := os.MkdirTemp("", "fsd")
	if err != nil {
		t.Fatal(err)
	}
	if unitDir == "" {
		unitDir = filepath.Join(dir, "home", ".config", "systemd", "user")
	}
	f, err := NewFake(dir, unitDir, true)
	if err != nil {
		_ = os.RemoveAll(dir)
		t.Fatal(err)
	}
	f.User.OnViolation(func(msg string) { t.Errorf("VIOLATION: %s", msg) })
	f.System.OnViolation(func(msg string) { t.Errorf("VIOLATION: %s", msg) })
	if exe, err := os.Executable(); err == nil {
		_ = os.Symlink(exe, f.Journalctl())
	}
	t.Cleanup(func() {
		f.Close()
		_ = os.RemoveAll(dir)
	})
	return f
}

// Journalctl is the fake journalctl to configure in the provider.
func (f *Fake) Journalctl() string { return filepath.Join(f.Dir, JournalctlName) }

// CgroupDir is a directory for fake cgroup files.
func (f *Fake) CgroupDir() string { return filepath.Join(f.Dir, "cgroup") }

// Close stops everything.
func (f *Fake) Close() {
	if f.srv != nil {
		_ = f.srv.Close()
	}
	for _, s := range []*Server{f.User, f.System} {
		if s != nil {
			s.Close()
			s.daemon.Stop()
		}
	}
	_ = os.Remove(filepath.Join(f.Dir, ControlName))
}

// UnitFile is the fragment path of a user unit file named name.
func (f *Fake) UnitFile(name string) string { return filepath.Join(f.UnitDir, name) }

// Tick ticks every manager.
func (f *Fake) Tick() {
	for _, s := range []*Server{f.User, f.System} {
		if s != nil {
			s.Tick()
		}
	}
}

func (f *Fake) handle(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Cmd   string       `json:"cmd"`
		Args  []string     `json:"args"`
		Query journalQuery `json:"query"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.Cmd == "journal" {
		s := f.User
		if req.Query.Scope == ScopeSystem {
			s = f.System
		}
		if s == nil {
			http.Error(w, "no such scope", http.StatusBadRequest)
			return
		}
		s.serveJournal(w, r, req.Query)
		return
	}
	out, err := f.Run(req.Cmd, req.Args)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	_, _ = io.WriteString(w, out)
}

// target splits "system:NAME" into the system manager and NAME; plain
// names are user units.
func (f *Fake) target(arg string) (*Server, string, error) {
	if name, ok := strings.CutPrefix(arg, "system:"); ok {
		if f.System == nil {
			return nil, "", fmt.Errorf("there is no system manager")
		}
		return f.System, name, nil
	}
	return f.User, strings.TrimPrefix(arg, "user:"), nil
}

// Run executes one control command (see the development guide).
func (f *Fake) Run(cmd string, a []string) (string, error) {
	need := func(n int) error {
		if len(a) < n {
			return fmt.Errorf("%s needs %d argument(s)", cmd, n)
		}
		return nil
	}
	ok := "ok\n"
	switch cmd {
	case "list":
		var b strings.Builder
		for _, s := range []*Server{f.User, f.System} {
			if s == nil {
				continue
			}
			for _, n := range s.Names() {
				u, _ := s.Get(n)
				if u.Template {
					fmt.Fprintf(&b, "%-6s %-30s template\n", s.scope, n)
					continue
				}
				fmt.Fprintf(&b, "%-6s %-30s %-12s %-12s result=%-9s restarts=%-3d boot=%-9s restart=%-10s pid=%d\n",
					s.scope, n, u.ActiveState, u.SubState, u.Result, u.NRestarts, u.UnitFileState, u.Restart, u.MainPID)
			}
			fmt.Fprintf(&b, "%-6s bus %s\n", s.scope, map[bool]string{true: "up", false: "down"}[s.IsUp()])
		}
		return b.String(), nil
	case "create":
		if err := need(1); err != nil {
			return "", err
		}
		s, name, err := f.target(a[0])
		if err != nil {
			return "", err
		}
		if _, exists := s.Get(name); exists {
			return "", fmt.Errorf("unit %s already exists", name)
		}
		u := Unit{Name: name, Description: "Fake " + name, ActiveState: "active", UnitFileState: "disabled", Restart: "no"}
		if s.scope == ScopeUser {
			u.FragmentPath = f.UnitFile(name)
		} else {
			u.FragmentPath = "/etc/systemd/system/" + name
		}
		if len(a)%2 == 0 {
			return "", fmt.Errorf("create: option %s needs a value", a[len(a)-1])
		}
		for i := 1; i+1 < len(a); i += 2 {
			switch v := a[i+1]; a[i] {
			case "--state":
				u.ActiveState = v
			case "--boot":
				u.UnitFileState = v
			case "--restart":
				u.Restart = v
			case "--exec":
				u.ExecStart = strings.Fields(v)
			case "--fragment":
				u.FragmentPath = v
			case "--description":
				u.Description = v
			default:
				return "", fmt.Errorf("create: unknown option %s (use --state, --boot, --restart, --exec, --fragment, --description)", a[i])
			}
		}
		switch u.ActiveState {
		case "active", "inactive", "failed":
		default:
			return "", fmt.Errorf("create: --state must be active, inactive or failed")
		}
		if u.ActiveState == "failed" {
			u.Result, u.ExecMainCode, u.ExecMainCodeS = "exit-code", 1, 1
		}
		u.Template = strings.HasSuffix(name, "@.service")
		s.Add(u)
		return ok, nil
	case "remove":
		if err := need(1); err != nil {
			return "", err
		}
		s, name, err := f.target(a[0])
		if err != nil {
			return "", err
		}
		if _, exists := s.Get(name); !exists {
			return "", fmt.Errorf("unit %s does not exist", name)
		}
		s.Remove(name)
		return ok, nil
	case "state":
		if err := need(2); err != nil {
			return "", err
		}
		s, name, err := f.target(a[0])
		if err != nil {
			return "", err
		}
		switch a[1] {
		case "active", "inactive", "activating", "deactivating", "reloading":
		case "failed":
			return ok, s.Fail(name, 1)
		default:
			return "", fmt.Errorf("state must be active, inactive, failed, activating, deactivating or reloading")
		}
		s.Flap(name, false)
		return ok, s.SetState(name, a[1])
	case "fail":
		if err := need(1); err != nil {
			return "", err
		}
		s, name, err := f.target(a[0])
		if err != nil {
			return "", err
		}
		code := int64(1)
		if len(a) > 1 {
			if code, err = strconv.ParseInt(a[1], 10, 32); err != nil {
				return "", err
			}
		}
		return ok, s.Fail(name, int32(code))
	case "fail-start":
		if err := need(1); err != nil {
			return "", err
		}
		s, name, err := f.target(a[0])
		if err != nil {
			return "", err
		}
		return ok, s.Mutate(name, func(u *Unit) { u.FailStart = true })
	case "flap":
		if err := need(2); err != nil {
			return "", err
		}
		s, name, err := f.target(a[0])
		if err != nil {
			return "", err
		}
		if _, exists := s.Get(name); !exists {
			return "", fmt.Errorf("unit %s does not exist", name)
		}
		s.Flap(name, a[1] == "on")
		return ok, nil
	case "boot":
		if err := need(2); err != nil {
			return "", err
		}
		s, name, err := f.target(a[0])
		if err != nil {
			return "", err
		}
		return ok, s.SetBoot(name, a[1])
	case "bus":
		if err := need(2); err != nil {
			return "", err
		}
		s := f.User
		if a[0] == ScopeSystem {
			s = f.System
		}
		if s == nil {
			return "", fmt.Errorf("there is no %s manager", a[0])
		}
		switch a[1] {
		case "down":
			s.Down()
			return ok, nil
		case "up":
			return ok, s.Up()
		}
		return "", fmt.Errorf("bus SCOPE down|up")
	case "log":
		if err := need(2); err != nil {
			return "", err
		}
		s, name, err := f.target(a[0])
		if err != nil {
			return "", err
		}
		prio := 6
		text := a[1:]
		if p, err := strconv.Atoi(a[1]); err == nil && len(a) > 2 && p >= 0 && p <= 7 {
			prio, text = p, a[2:]
		}
		s.Log(name, prio, strings.Join(text, " "))
		return ok, nil
	case "logs-fail":
		if err := need(2); err != nil {
			return "", err
		}
		s := f.User
		if a[0] == ScopeSystem {
			s = f.System
		}
		if s == nil {
			return "", fmt.Errorf("there is no %s manager", a[0])
		}
		mode := a[1]
		switch mode {
		case "off":
			mode = ""
		case "error", "permission", "hint":
		default:
			return "", fmt.Errorf("logs-fail SCOPE off|error|permission|hint")
		}
		s.SetLogsFail(mode)
		return ok, nil
	case "calls":
		var b strings.Builder
		for _, s := range []*Server{f.User, f.System} {
			if s == nil {
				continue
			}
			counts := map[string]int{}
			for _, c := range s.Calls() {
				counts[c]++
			}
			keys := make([]string, 0, len(counts))
			for k := range counts {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				fmt.Fprintf(&b, "%-6s %-60s %d\n", s.scope, k, counts[k])
			}
			for _, v := range s.Violations() {
				fmt.Fprintf(&b, "%-6s VIOLATION %s\n", s.scope, v)
			}
		}
		return b.String(), nil
	}
	return "", fmt.Errorf("unknown command %q", cmd)
}
