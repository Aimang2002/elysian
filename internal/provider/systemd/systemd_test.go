package systemd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/provider/systemd/systemdtest"
)

func TestMain(m *testing.M) {
	// The fake journalctl is this test binary started through a symlink.
	systemdtest.MaybeJournalctl()
	os.Exit(m.Run())
}

// selfCgroup puts the provider inside the user unit elysian.service.
const selfCgroup = "0::/user.slice/user-1000.slice/user@1000.service/app.slice/elysian.service\n"

func options(f *systemdtest.Fake) Options {
	return Options{UserBus: f.User.Address(), SystemBus: f.System.Address(), Journalctl: f.Journalctl(), CgroupRoot: f.CgroupDir(),
		UserUnitDir: f.UnitDir, SelfCgroup: func() (string, error) { return selfCgroup, nil },
		Timeout: 2 * time.Second, JobTimeout: 5 * time.Second, Reconnect: 50 * time.Millisecond, SystemPoll: 200 * time.Millisecond,
		LogsProbe: 300 * time.Millisecond, Account: "tester", Euid: func() int { return 1000 }}
}

func setup(t *testing.T) (*systemdtest.Fake, *Provider) {
	t.Helper()
	f := systemdtest.Start(t)
	f.User.SetCgroupRoot(f.CgroupDir())
	f.System.SetCgroupRoot(f.CgroupDir())
	p := New(options(f))
	t.Cleanup(p.Close)
	return f, p
}

func ref(name, scope, unit string) core.Ref {
	id := core.UnitID{Node: "local", Provider: Kind, Name: name}
	return core.Ref{ID: id, Spec: core.RawSpec{ID: id, Config: map[string]any{Kind: map[string]any{"scope": scope, "unit": unit}}}}
}

func userUnit(f *systemdtest.Fake, u systemdtest.Unit) {
	if u.FragmentPath == "" {
		u.FragmentPath = f.UnitFile(u.Name)
	}
	f.User.Add(u)
}

func noSecret(t *testing.T, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), systemdtest.Secret) || strings.Contains(string(b), "ELYSIAN_FAKE_SECRET") {
		t.Fatalf("the unit environment leaked: %s", b)
	}
}

func TestValidate(t *testing.T) {
	p := New(Options{UserBus: "unix:path=/nonexistent", SystemBus: "unix:path=/nonexistent", SelfCgroup: func() (string, error) { return selfCgroup, nil }})
	defer p.Close()
	raw := func(sec any, extra ...string) core.RawSpec {
		cfg := map[string]any{"systemd": sec}
		for _, e := range extra {
			cfg[e] = true
		}
		return core.RawSpec{Config: cfg}
	}
	cases := []struct {
		name  string
		raw   core.RawSpec
		field string
		code  core.FieldCode
	}{
		{"ok user", raw(map[string]any{"scope": "user", "unit": "bticket-monitor.service"}), "", ""},
		{"ok system", raw(map[string]any{"scope": "system", "unit": "cron.service"}), "", ""},
		{"ok instance", raw(map[string]any{"scope": "user", "unit": "tunnel@home.service"}), "", ""},
		{"ok system unit named like ours", raw(map[string]any{"scope": "system", "unit": "elysian.service"}), "", ""},
		{"no section", core.RawSpec{Config: map[string]any{}}, "systemd", core.FieldRequired},
		{"not a mapping", raw("x"), "systemd", core.FieldType},
		{"no scope", raw(map[string]any{"unit": "a.service"}), "systemd.scope", core.FieldRequired},
		{"bad scope", raw(map[string]any{"scope": "root", "unit": "a.service"}), "systemd.scope", core.FieldOneOf},
		{"no unit", raw(map[string]any{"scope": "user"}), "systemd.unit", core.FieldRequired},
		{"unit not string", raw(map[string]any{"scope": "user", "unit": 3}), "systemd.unit", core.FieldType},
		{"template", raw(map[string]any{"scope": "user", "unit": "tunnel@.service"}), "systemd.unit", core.FieldTemplateUnit},
		{"timer", raw(map[string]any{"scope": "user", "unit": "backup.timer"}), "systemd.unit", core.FieldInvalidName},
		{"no suffix", raw(map[string]any{"scope": "user", "unit": "backup"}), "systemd.unit", core.FieldInvalidName},
		{"leading dash", raw(map[string]any{"scope": "user", "unit": "-x.service"}), "systemd.unit", core.FieldInvalidName},
		{"slash", raw(map[string]any{"scope": "user", "unit": "../x.service"}), "systemd.unit", core.FieldInvalidName},
		{"space", raw(map[string]any{"scope": "user", "unit": "a b.service"}), "systemd.unit", core.FieldInvalidName},
		{"self", raw(map[string]any{"scope": "user", "unit": "elysian.service"}), "systemd.unit", core.FieldSelfUnit},
		{"unknown key", raw(map[string]any{"scope": "user", "unit": "a.service", "file": "x"}), "systemd.file", core.FieldUnknown},
		{"unknown section", raw(map[string]any{"scope": "user", "unit": "a.service"}, "process"), "process", core.FieldUnknown},
	}
	for _, c := range cases {
		err := p.Validate(c.raw)
		if c.field == "" {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		var ve *core.ValidationError
		if !errors.As(err, &ve) {
			t.Errorf("%s: want a validation error, got %v", c.name, err)
			continue
		}
		found := false
		for _, fe := range ve.Fields {
			if fe.Field == c.field && fe.Code == c.code {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: want %s %s, got %+v", c.name, c.field, c.code, ve.Fields)
		}
	}
}

func TestParseSelfUnit(t *testing.T) {
	cases := []struct {
		content string
		want    unitRef
		ok      bool
	}{
		{"0::/user.slice/user-1000.slice/user@1000.service/app.slice/elysian.service\n", unitRef{ScopeUser, "elysian.service"}, true},
		{"0::/user.slice/user-1000.slice/user@1000.service/app.slice/elysian.service/sub\n", unitRef{ScopeUser, "elysian.service"}, true},
		{"0::/system.slice/elysian.service\n", unitRef{ScopeSystem, "elysian.service"}, true},
		{"0::/user.slice/user-1000.slice/user@1000.service/init.scope\n", unitRef{ScopeSystem, "user@1000.service"}, true},
		{"0::/user.slice/user-1000.slice/session-18.scope\n", unitRef{}, false},
		{"12:pids:/x\n", unitRef{}, false},
		{"", unitRef{}, false},
	}
	for _, c := range cases {
		got, ok := parseSelfUnit(c.content)
		if got != c.want || ok != c.ok {
			t.Errorf("%q: got %v %v, want %v %v", c.content, got, ok, c.want, c.ok)
		}
	}
}

func TestStateMapping(t *testing.T) {
	f, p := setup(t)
	now := time.Now()
	userUnit(f, systemdtest.Unit{Name: "running.service", ActiveState: "active", UnitFileState: "enabled", Restart: "always", NRestarts: 2,
		StartedAt: now.Add(-time.Hour), ExecStart: []string{"/bin/app", "--port=1"}, Description: "Running"})
	userUnit(f, systemdtest.Unit{Name: "stopped.service", ActiveState: "inactive"})
	userUnit(f, systemdtest.Unit{Name: "crashed.service", ActiveState: "inactive", Result: "exit-code", ExecMainCode: 1, ExecMainCodeS: 3})
	userUnit(f, systemdtest.Unit{Name: "failed.service", ActiveState: "failed", Result: "exit-code", ExecMainCode: 1, ExecMainCodeS: 2})
	userUnit(f, systemdtest.Unit{Name: "killed.service", ActiveState: "failed", Result: "signal", ExecMainCode: 2, ExecMainCodeS: 9})
	userUnit(f, systemdtest.Unit{Name: "starting.service", ActiveState: "activating", SubState: "start"})
	userUnit(f, systemdtest.Unit{Name: "restarting.service", ActiveState: "activating", SubState: "auto-restart", Result: "exit-code", ExecMainCode: 1, ExecMainCodeS: 1})
	userUnit(f, systemdtest.Unit{Name: "reloading.service", ActiveState: "reloading", SubState: "reload"})
	userUnit(f, systemdtest.Unit{Name: "stopping.service", ActiveState: "deactivating", SubState: "stop"})
	userUnit(f, systemdtest.Unit{Name: "unloaded.service", ActiveState: "inactive", Unloaded: true, UnitFileState: "disabled"})
	f.System.Add(systemdtest.Unit{Name: "cron.service", ActiveState: "active", UnitFileState: "enabled", FragmentPath: "/lib/systemd/system/cron.service"})
	ctx := context.Background()
	cases := []struct {
		name, scope, unit string
		phase             core.Phase
		reason            string
		check             func(o core.Observation) string
	}{
		{"a", ScopeUser, "running.service", core.PhaseRunning, "", func(o core.Observation) string {
			if o.PID == 0 || o.StartedAt.IsZero() || o.Restarts != 2 || o.BootSetting == nil || !o.BootSetting.Enabled ||
				o.BootSetting.Kind != "unit_file_state" || o.BootSetting.Value != "enabled" || o.BootSetting.OffValue != "disabled" {
				return fmt.Sprintf("running details %+v %+v", o, o.BootSetting)
			}
			a := o.Attributes
			if a["scope"] != "user" || a["exec_start"] != "/bin/app --port=1" || a["restart"] != "always" || a["unit_file_state"] != "enabled" ||
				a["fragment_path"] != f.UnitFile("running.service") || a["n_restarts"] != "2" || a["description"] != "Running" {
				return fmt.Sprintf("attributes %v", a)
			}
			if len(o.CapabilityNotes) != 0 || len(o.Unavailable) != 0 {
				return "user unit restricted"
			}
			return ""
		}},
		{"b", ScopeUser, "stopped.service", core.PhaseStopped, "", func(o core.Observation) string {
			if o.Exit != nil || o.BootSetting.Enabled {
				return "stopped details"
			}
			return ""
		}},
		{"c", ScopeUser, "crashed.service", core.PhaseFailed, "", func(o core.Observation) string {
			if o.Exit == nil || o.Exit.Reason != core.ExitCode || *o.Exit.Code != 3 {
				return fmt.Sprintf("exit %+v", o.Exit)
			}
			return ""
		}},
		{"d", ScopeUser, "failed.service", core.PhaseFailed, "", func(o core.Observation) string {
			if o.Exit == nil || *o.Exit.Code != 2 {
				return "exit code"
			}
			return ""
		}},
		{"e", ScopeUser, "killed.service", core.PhaseFailed, "", func(o core.Observation) string {
			if o.Exit == nil || o.Exit.Reason != core.ExitSignaled || o.Exit.Signal != "SIGKILL" {
				return fmt.Sprintf("signal %+v", o.Exit)
			}
			return ""
		}},
		{"f", ScopeUser, "starting.service", core.PhaseStarting, "", nil},
		{"g", ScopeUser, "restarting.service", core.PhaseBackoff, "", nil},
		{"h", ScopeUser, "reloading.service", core.PhaseStarting, "", nil},
		{"i", ScopeUser, "stopping.service", core.PhaseStopping, "", nil},
		{"j", ScopeUser, "unloaded.service", core.PhaseStopped, "", nil},
		{"k", ScopeUser, "missing.service", core.PhaseUnknown, core.ReasonUnitNotFound, func(o core.Observation) string {
			if o.ProviderUnavailable || o.ReasonParams["unit"] != "missing.service" || !slices.Contains(o.Unavailable, core.CapStart) {
				return "not found details"
			}
			return ""
		}},
		{"l", ScopeSystem, "cron.service", core.PhaseRunning, "", func(o core.Observation) string {
			// No polkit on the fake bus: nothing is allowed.
			if len(o.CapabilityNotes) != 4 || o.CapabilityNotes[0].Code != "system_scope_not_permitted" ||
				o.CapabilityNotes[0].Params["user"] != "tester" || o.Attributes["scope"] != "system" {
				return fmt.Sprintf("system notes %+v", o.CapabilityNotes)
			}
			if !slices.Equal(o.Unavailable, controlCaps) {
				return fmt.Sprintf("system unavailable %v", o.Unavailable)
			}
			return ""
		}},
	}
	for _, c := range cases {
		o, err := p.Observe(ctx, ref(c.name, c.scope, c.unit))
		if err != nil {
			t.Fatalf("%s: %v", c.unit, err)
		}
		noSecret(t, o)
		if o.Phase != c.phase || o.ReasonCode != c.reason {
			t.Errorf("%s: phase %s reason %q, want %s %q (%s)", c.unit, o.Phase, o.ReasonCode, c.phase, c.reason, o.Message)
			continue
		}
		if c.check != nil {
			if msg := c.check(o); msg != "" {
				t.Errorf("%s: %s", c.unit, msg)
			}
		}
	}
}

func TestCapabilities(t *testing.T) {
	_, p := setup(t)
	user := core.UnitCapabilities(p, ref("a", ScopeUser, "a.service"))
	for _, c := range []core.Capability{core.CapStart, core.CapStop, core.CapRestart, core.CapSetBoot, core.CapLogs, core.CapStats} {
		if !user.Has(c) {
			t.Errorf("user unit lacks %s", c)
		}
	}
	// What the system allows is decided per observation (SPEC-0015), not
	// declared: the declared set of a system unit is the user unit's.
	sys := core.UnitCapabilities(p, ref("b", ScopeSystem, "cron.service"))
	if sys.Has(core.CapExec) || user.Has(core.CapExec) {
		t.Error("a systemd unit has exec")
	}
	for _, c := range []core.Capability{core.CapStart, core.CapStop, core.CapRestart, core.CapSetBoot, core.CapLogs, core.CapStats, core.CapEdit, core.CapDelete} {
		if !sys.Has(c) {
			t.Errorf("system unit lacks %s", c)
		}
	}
	if p.Defaults().AutoRepair || p.StopsBeforeDelete() {
		t.Error("systemd units: no auto repair by default, delete only unregisters")
	}
	if d := p.Display(); d.Code != "SYSD" || d.Title != "系统服务" || d.Icon != "systemd" || d.Order != 30 {
		t.Errorf("display %+v", d)
	}
}

func TestControl(t *testing.T) {
	f, p := setup(t)
	userUnit(f, systemdtest.Unit{Name: "app.service", ActiveState: "inactive"})
	f.System.Add(systemdtest.Unit{Name: "cron.service", ActiveState: "active"})
	ctx := context.Background()
	r := ref("app", ScopeUser, "app.service")
	phase := func() core.Phase {
		o, _ := p.Observe(ctx, r)
		return o.Phase
	}
	if err := p.Start(ctx, r, core.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	// Start waits for the job: the unit is active when it returns.
	if ph := phase(); ph != core.PhaseRunning {
		t.Fatalf("after start: %s", ph)
	}
	if err := p.Start(ctx, r, core.StartOptions{}); err != nil {
		t.Fatalf("start is idempotent: %v", err)
	}
	if err := p.Restart(ctx, r); err != nil {
		t.Fatal(err)
	}
	if ph := phase(); ph != core.PhaseRunning {
		t.Fatalf("after restart: %s", ph)
	}
	if err := p.Stop(ctx, r, core.StopOptions{}); err != nil {
		t.Fatal(err)
	}
	if ph := phase(); ph != core.PhaseStopped {
		t.Fatalf("after stop: %s", ph)
	}
	if err := p.Stop(ctx, r, core.StopOptions{}); err != nil {
		t.Fatalf("stop is idempotent: %v", err)
	}
	// A failing start job is an error and the unit is failed.
	_ = f.User.Mutate("app.service", func(u *systemdtest.Unit) { u.FailStart = true })
	err := p.Start(ctx, r, core.StartOptions{})
	if !core.IsCode(err, core.CodeConflict) || !strings.Contains(err.Error(), "failed") {
		t.Fatalf("failing start: %v", err)
	}
	if ph := phase(); ph != core.PhaseFailed {
		t.Fatalf("after failed start: %s", ph)
	}
	// Missing unit.
	if err := p.Start(ctx, ref("gone", ScopeUser, "gone.service"), core.StartOptions{}); !core.IsCode(err, core.CodeNotFound) {
		t.Fatalf("missing unit: %v", err)
	}
}

// TestSystemControl: controls of a system unit go over the system bus;
// systemd refusing them is forbidden with a message naming the account,
// the verb and the unit (SPEC-0015 2.3); allowed, they work like the
// user unit's.
func TestSystemControl(t *testing.T) {
	f, p := setup(t)
	f.System.Add(systemdtest.Unit{Name: "cron.service", ActiveState: "active", UnitFileState: "enabled", FragmentPath: "/lib/systemd/system/cron.service"})
	ctx := context.Background()
	r := ref("cron", ScopeSystem, "cron.service")
	for verb, fn := range map[string]func() error{
		"start":   func() error { return p.Start(ctx, r, core.StartOptions{}) },
		"stop":    func() error { return p.Stop(ctx, r, core.StopOptions{}) },
		"restart": func() error { return p.Restart(ctx, r) },
		"disable": func() error { return p.SetBoot(ctx, r, false) },
	} {
		err := fn()
		var ce *core.Error
		if !errors.As(err, &ce) || ce.Code != core.CodeForbidden {
			t.Fatalf("%s refused by systemd: %v", verb, err)
		}
		if want := "the panel runs as tester and the system does not allow it to " + verb + " cron.service"; !strings.Contains(ce.Message, want) ||
			!strings.Contains(ce.Hint, "root") || !strings.Contains(ce.Hint, "polkit") {
			t.Fatalf("%s: %q (hint %q), want %q", verb, ce.Message, ce.Hint, want)
		}
	}
	if u, _ := f.System.Get("cron.service"); u.ActiveState != "active" || u.UnitFileState != "enabled" {
		t.Fatalf("a refused control changed the unit: %+v", u)
	}
	if n := f.User.CountCalls(systemdtest.IfaceManager + ".StopUnit"); n != 0 {
		t.Fatalf("a system control went to the user bus (%d)", n)
	}

	// Allowed: start, stop, restart and the boot toggle over the system bus,
	// waiting for the job without Subscribe.
	f.System.SetDenyControl(false)
	phase := func() core.Phase {
		o, _ := p.Observe(ctx, r)
		return o.Phase
	}
	if err := p.Stop(ctx, r, core.StopOptions{}); err != nil {
		t.Fatal(err)
	}
	if ph := phase(); ph != core.PhaseStopped {
		t.Fatalf("after stop: %s", ph)
	}
	if err := p.Start(ctx, r, core.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	if ph := phase(); ph != core.PhaseRunning {
		t.Fatalf("after start: %s", ph)
	}
	if err := p.Restart(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := p.SetBoot(ctx, r, false); err != nil {
		t.Fatal(err)
	}
	if u, _ := f.System.Get("cron.service"); u.UnitFileState != "disabled" {
		t.Fatalf("after disable %+v", u)
	}
	if err := p.SetBoot(ctx, r, true); err != nil {
		t.Fatal(err)
	}
	if u, _ := f.System.Get("cron.service"); u.UnitFileState != "enabled" || u.ActiveState != "active" {
		t.Fatalf("after enable %+v", u)
	}
	for _, m := range []string{"StartUnit", "StopUnit", "RestartUnit", "EnableUnitFiles", "DisableUnitFiles", "Reload"} {
		if f.System.CountCalls(systemdtest.IfaceManager+"."+m) == 0 {
			t.Errorf("%s never reached the system bus", m)
		}
	}
	if n := f.System.CountCalls(systemdtest.IfaceManager + ".Subscribe"); n != 0 {
		t.Fatal("the system bus was subscribed")
	}
	if _, err := p.ScheduleRestore(ctx, r, time.Minute); !core.IsCode(err, core.CodeUnsupported) {
		t.Fatalf("automatic restore of a system unit: %v", err)
	}
}

// testClock is the system clock with a settable Now.
type testClock struct {
	core.SystemClock
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// TestSystemPermissions: which controls a system unit offers follows the
// account's permissions (SPEC-0015 2.2): root everything, otherwise what
// polkit allows, polkit unreachable nothing; answers are kept a minute.
func TestSystemPermissions(t *testing.T) {
	f := systemdtest.Start(t)
	f.System.Add(systemdtest.Unit{Name: "cron.service", ActiveState: "active", UnitFileState: "enabled", FragmentPath: "/lib/systemd/system/cron.service"})
	ctx := context.Background()
	type question struct {
		action string
		unit   string
		verb   string
	}
	var mu sync.Mutex
	var asked []question
	answer := func(action string, details map[string]string) (bool, error) { return false, nil }
	clock := &testClock{now: time.Unix(1700000000, 0)}
	euid := 1000
	opts := options(f)
	opts.Clock = clock
	opts.Euid = func() int { return euid }
	opts.Authorize = func(_ context.Context, action string, details map[string]string) (bool, error) {
		mu.Lock()
		asked = append(asked, question{action, details["unit"], details["verb"]})
		a := answer
		mu.Unlock()
		return a(action, details)
	}
	p := New(opts)
	t.Cleanup(p.Close)
	r := ref("cron", ScopeSystem, "cron.service")
	denied := func() []core.Capability {
		t.Helper()
		o, err := p.Observe(ctx, r)
		if err != nil || o.Phase != core.PhaseRunning {
			t.Fatalf("observe: %v %+v", err, o)
		}
		var out []core.Capability
		for _, n := range o.CapabilityNotes {
			if n.Code != noteNotPermitted || n.Params["user"] != "tester" {
				t.Fatalf("note %+v", n)
			}
			out = append(out, n.Capability)
		}
		if !slices.Equal(out, o.Unavailable) {
			t.Fatalf("notes %v, unavailable %v", out, o.Unavailable)
		}
		return out
	}
	reset := func(a func(string, map[string]string) (bool, error)) {
		mu.Lock()
		answer, asked = a, nil
		mu.Unlock()
		clock.advance(time.Minute) // the cache is outdated
	}
	nAsked := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(asked)
	}

	// Root: everything, polkit is never asked.
	euid = 0
	if d := denied(); len(d) != 0 || nAsked() != 0 {
		t.Fatalf("root: denied %v, asked %d", d, nAsked())
	}
	euid = 1000

	// polkit says no: nothing; the questions are systemd's own.
	reset(func(string, map[string]string) (bool, error) { return false, nil })
	if d := denied(); !slices.Equal(d, controlCaps) {
		t.Fatalf("polkit no: denied %v", d)
	}
	mu.Lock()
	want := []question{{actionManageUnits, "cron.service", "start"}, {actionManageUnits, "cron.service", "stop"},
		{actionManageUnits, "cron.service", "restart"}, {actionManageUnitFiles, "", ""}}
	got := slices.Clone(asked)
	mu.Unlock()
	if !slices.Equal(got, want) {
		t.Fatalf("questions %v, want %v", got, want)
	}

	// polkit says yes to everything.
	reset(func(string, map[string]string) (bool, error) { return true, nil })
	if d := denied(); len(d) != 0 {
		t.Fatalf("polkit yes: denied %v", d)
	}
	// Partly: starting only, and unit files without reloading.
	reset(func(action string, d map[string]string) (bool, error) {
		return action == actionManageUnitFiles || d["verb"] == "start", nil
	})
	if d := denied(); !slices.Equal(d, []core.Capability{core.CapStop, core.CapRestart, core.CapSetBoot}) {
		t.Fatalf("polkit partly: denied %v", d)
	}

	// polkit unreachable: nothing.
	reset(func(string, map[string]string) (bool, error) {
		return false, errors.New("org.freedesktop.DBus.Error.ServiceUnknown")
	})
	if d := denied(); !slices.Equal(d, controlCaps) {
		t.Fatalf("polkit unreachable: denied %v", d)
	}

	// Answers are kept: a new rule shows after the cache expires.
	reset(func(string, map[string]string) (bool, error) { return false, nil })
	_ = denied()
	n := nAsked()
	mu.Lock()
	answer = func(string, map[string]string) (bool, error) { return true, nil }
	mu.Unlock()
	clock.advance(30 * time.Second)
	if d := denied(); !slices.Equal(d, controlCaps) || nAsked() != n {
		t.Fatalf("within the minute: denied %v, asked %d more", d, nAsked()-n)
	}
	clock.advance(31 * time.Second)
	if d := denied(); len(d) != 0 || nAsked() == n {
		t.Fatalf("after the minute: denied %v, asked %d more", d, nAsked()-n)
	}

	// User units never ask.
	userUnit(f, systemdtest.Unit{Name: "app.service", ActiveState: "active"})
	reset(func(string, map[string]string) (bool, error) { return false, nil })
	if o, _ := p.Observe(ctx, ref("app", ScopeUser, "app.service")); len(o.CapabilityNotes) != 0 || nAsked() != 0 {
		t.Fatalf("user unit: notes %v, asked %d", o.CapabilityNotes, nAsked())
	}
}

// TestPolkitQuestion: the default Authorize asks polkit on the system bus
// about the provider's own connection, without interaction.
func TestPolkitQuestion(t *testing.T) {
	f, p := setup(t)
	f.System.Add(systemdtest.Unit{Name: "cron.service", ActiveState: "active", UnitFileState: "enabled", FragmentPath: "/lib/systemd/system/cron.service"})
	pk, err := systemdtest.StartPolkit(f.System, func(action string, d map[string]string) bool {
		return action == actionManageUnits && d["unit"] == "cron.service" && d["verb"] != "stop"
	})
	if err != nil {
		t.Fatal(err)
	}
	defer pk.Close()
	o, err := p.Observe(context.Background(), ref("cron", ScopeSystem, "cron.service"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(o.Unavailable, []core.Capability{core.CapStop, core.CapSetBoot}) {
		t.Fatalf("unavailable %v (notes %v)", o.Unavailable, o.CapabilityNotes)
	}
	asked := pk.Asked()
	if len(asked) != 4 {
		t.Fatalf("questions %+v", asked)
	}
	for _, q := range asked {
		if q.Subject != "system-bus-name" || !strings.HasPrefix(q.Name, ":") || q.Flags != 0 {
			t.Fatalf("question %+v", q)
		}
	}
	if q := asked[0]; q.Action != actionManageUnits || q.Details["unit"] != "cron.service" || q.Details["verb"] != "start" {
		t.Fatalf("first question %+v", q)
	}
}

func TestJobOrderAndTimeout(t *testing.T) {
	f, p := setup(t)
	userUnit(f, systemdtest.Unit{Name: "app.service", ActiveState: "inactive"})
	ctx := context.Background()
	r := ref("app", ScopeUser, "app.service")
	// JobRemoved before the method reply: still matched.
	f.User.SetSignalBeforeReply(true)
	if err := p.Start(ctx, r, core.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := p.Stop(ctx, r, core.StopOptions{}); err != nil {
		t.Fatal(err)
	}
	f.User.SetSignalBeforeReply(false)
	// A job that does not finish in time.
	f.User.SetJobDelay(time.Second)
	p.opts.JobTimeout = 200 * time.Millisecond
	if err := p.Start(ctx, r, core.StartOptions{}); !core.IsCode(err, core.CodeTimeout) {
		t.Fatalf("slow job: %v", err)
	}
	// A cancelled context ends the wait.
	userUnit(f, systemdtest.Unit{Name: "slow.service", ActiveState: "inactive"})
	cctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	p.opts.JobTimeout = 5 * time.Second
	if err := p.Start(cctx, ref("slow", ScopeUser, "slow.service"), core.StartOptions{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancelled: %v", err)
	}
}

func TestSetBoot(t *testing.T) {
	f, p := setup(t)
	userUnit(f, systemdtest.Unit{Name: "app.service", ActiveState: "active", UnitFileState: "disabled"})
	userUnit(f, systemdtest.Unit{Name: "static.service", ActiveState: "active", UnitFileState: "static", NoInstall: true})
	ctx := context.Background()
	r := ref("app", ScopeUser, "app.service")
	if err := p.SetBoot(ctx, r, true); err != nil {
		t.Fatal(err)
	}
	if u, _ := f.User.Get("app.service"); u.UnitFileState != "enabled" {
		t.Fatalf("enable: %s", u.UnitFileState)
	}
	if f.User.CountCalls(mEnable) != 1 || f.User.CountCalls(mReload) != 1 {
		t.Fatalf("calls %v", f.User.Calls())
	}
	if err := p.SetBoot(ctx, r, true); err != nil || f.User.CountCalls(mEnable) != 1 {
		t.Fatalf("enable twice: %v", err)
	}
	if err := p.SetBoot(ctx, r, false); err != nil {
		t.Fatal(err)
	}
	if u, _ := f.User.Get("app.service"); u.UnitFileState != "disabled" || u.ActiveState != "active" {
		t.Fatalf("disable: %+v", u)
	}
	if f.User.CountCalls(mDisable) != 1 || f.User.CountCalls(mReload) != 2 {
		t.Fatalf("calls %v", f.User.Calls())
	}
	if err := p.SetBoot(ctx, ref("s", ScopeUser, "static.service"), true); !core.IsCode(err, core.CodeUnsupported) {
		t.Fatalf("static: %v", err)
	}
	if err := p.SetBoot(ctx, ref("g", ScopeUser, "gone.service"), true); !core.IsCode(err, core.CodeNotFound) {
		t.Fatalf("gone: %v", err)
	}
}

// recorder collects observations from Watch.
type recorder struct {
	mu  sync.Mutex
	obs []core.Observation
}

func (r *recorder) run(t *testing.T, p *Provider) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	sink := make(chan core.Observation, 64)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = p.Watch(ctx, sink)
	}()
	go func() {
		for {
			select {
			case o := <-sink:
				r.mu.Lock()
				r.obs = append(r.obs, o)
				r.mu.Unlock()
			case <-ctx.Done():
				return
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
}

func (r *recorder) count(name string, pred func(core.Observation) bool) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, o := range r.obs {
		if o.ID.Name == name && pred(o) {
			n++
		}
	}
	return n
}

func (r *recorder) last(name string) (core.Observation, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.obs) - 1; i >= 0; i-- {
		if r.obs[i].ID.Name == name {
			return r.obs[i], true
		}
	}
	return core.Observation{}, false
}

func (r *recorder) waitFor(t *testing.T, name, what string, within time.Duration, pred func(core.Observation) bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if o, ok := r.last(name); ok && pred(o) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	o, _ := r.last(name)
	t.Fatalf("%s: no %s within %s; last %+v", name, what, within, o)
}

func phaseIs(ph core.Phase) func(core.Observation) bool {
	return func(o core.Observation) bool { return o.Phase == ph }
}

func unavailable(o core.Observation) bool {
	return o.ProviderUnavailable && o.ReasonCode == core.ReasonSystemdUnavailable
}

func TestWatch(t *testing.T) {
	f, p := setup(t)
	userUnit(f, systemdtest.Unit{Name: "app.service", ActiveState: "active"})
	f.System.Add(systemdtest.Unit{Name: "cron.service", ActiveState: "active"})
	ctx := context.Background()
	_, _ = p.Observe(ctx, ref("app", ScopeUser, "app.service"))
	_, _ = p.Observe(ctx, ref("cron", ScopeSystem, "cron.service"))
	var r recorder
	r.run(t, p)
	r.waitFor(t, "app", "resync", 2*time.Second, phaseIs(core.PhaseRunning))
	r.waitFor(t, "cron", "resync", 2*time.Second, phaseIs(core.PhaseRunning))

	// A change made outside the panel arrives through PropertiesChanged,
	// within a second (the reconciler's resync is 30s; nothing polls the
	// user bus).
	if err := f.User.SetState("app.service", "inactive"); err != nil {
		t.Fatal(err)
	}
	r.waitFor(t, "app", "stop", time.Second, phaseIs(core.PhaseStopped))
	_ = f.User.Fail("app.service", 7)
	r.waitFor(t, "app", "failure", time.Second, func(o core.Observation) bool {
		return o.Phase == core.PhaseFailed && o.Exit != nil && *o.Exit.Code == 7
	})

	// The unit file is removed: unit_not_found.
	f.User.Remove("app.service")
	r.waitFor(t, "app", "not found", time.Second, func(o core.Observation) bool { return o.ReasonCode == core.ReasonUnitNotFound })
	userUnit(f, systemdtest.Unit{Name: "app.service", ActiveState: "active"})
	r.waitFor(t, "app", "back", 2*time.Second, phaseIs(core.PhaseRunning))

	// System units have no signals (no Subscribe on the system bus) and
	// are polled.
	_ = f.System.SetState("cron.service", "inactive")
	r.waitFor(t, "cron", "poll", 2*time.Second, phaseIs(core.PhaseStopped))
	if f.System.CountCalls(mSubscribe) != 0 {
		t.Fatal("subscribed on the system bus")
	}

	// The user bus goes away: unknown, once; no repeats while it stays down.
	f.User.Down()
	r.waitFor(t, "app", "unavailable", 2*time.Second, unavailable)
	if o, _ := r.last("app"); o.ReasonParams["scope"] != "user" || o.ReasonParams["cause"] == "" {
		t.Fatalf("unavailable params %v", o.ReasonParams)
	}
	time.Sleep(600 * time.Millisecond) // several redials
	if n := r.count("app", unavailable); n != 1 {
		t.Fatalf("%d unavailable observations while the bus was down, want 1", n)
	}
	if o, _ := r.last("cron"); unavailable(o) {
		t.Fatal("the system unit was affected by the user bus")
	}
	// Changed while down; seen after the reconnect's full resync.
	_ = f.User.SetState("app.service", "inactive")
	if err := f.User.Up(); err != nil {
		t.Fatal(err)
	}
	r.waitFor(t, "app", "resync after reconnect", 3*time.Second, phaseIs(core.PhaseStopped))
	// Signals work again on the new connection.
	_ = f.User.SetState("app.service", "active")
	r.waitFor(t, "app", "signal after reconnect", time.Second, phaseIs(core.PhaseRunning))
}

func TestWatchDownAtStart(t *testing.T) {
	f, p := setup(t)
	userUnit(f, systemdtest.Unit{Name: "app.service", ActiveState: "active"})
	f.User.Down()
	ctx := context.Background()
	o, _ := p.Observe(ctx, ref("app", ScopeUser, "app.service"))
	if !unavailable(o) || o.ReasonParams["cause"] != causeSocketMissing || o.Phase != core.PhaseUnknown {
		t.Fatalf("down: %+v", o)
	}
	if err := p.Start(ctx, ref("app", ScopeUser, "app.service"), core.StartOptions{}); !core.IsCode(err, core.CodeProviderUnavailable) {
		t.Fatalf("start while down: %v", err)
	}
	var r recorder
	r.run(t, p)
	time.Sleep(400 * time.Millisecond)
	if n := r.count("app", unavailable); n != 1 {
		t.Fatalf("%d unavailable observations, want 1", n)
	}
	if err := f.User.Up(); err != nil {
		t.Fatal(err)
	}
	r.waitFor(t, "app", "connected", 3*time.Second, phaseIs(core.PhaseRunning))
}

// TestNoLoadLoop: systemd unloads inactive units nobody references and
// says so (UnitRemoved); loading one again says UnitNew and
// PropertiesChanged. The watcher must not keep reloading such a unit.
func TestNoLoadLoop(t *testing.T) {
	f, p := setup(t)
	f.User.SetGC(true)
	userUnit(f, systemdtest.Unit{Name: "idle.service", ActiveState: "inactive", Unloaded: true})
	_, _ = p.Observe(context.Background(), ref("idle", ScopeUser, "idle.service"))
	var r recorder
	r.run(t, p)
	time.Sleep(1500 * time.Millisecond)
	if n := f.User.CountCalls(mLoadUnit); n > 3 {
		t.Fatalf("LoadUnit called %d times for one idle unit", n)
	}
	// A real change still arrives.
	_ = f.User.SetState("idle.service", "active")
	r.waitFor(t, "idle", "start", 2*time.Second, phaseIs(core.PhaseRunning))
}

func TestDiscover(t *testing.T) {
	f, p := setup(t)
	f.Seed()
	userUnit(f, systemdtest.Unit{Name: "elysian.service", ActiveState: "active", UnitFileState: "enabled"}) // the panel itself
	before := len(f.User.Calls())
	items, err := p.Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	noSecret(t, items)
	got := map[string]core.Discovered{}
	for _, d := range items {
		got[d.Name] = d
	}
	for _, want := range []string{"demo-sysd-web.service", "inbox-notes.service", "Inbox-Backup.service", "inbox-tunnel@home.service"} {
		if _, ok := got[want]; !ok {
			t.Errorf("%s not discovered", want)
		}
	}
	for _, not := range []string{"elysian.service", "dbus.service", "gnome-keyring-daemon.service", "inbox-tunnel@.service", "cron.service"} {
		if _, ok := got[not]; ok {
			t.Errorf("%s discovered", not)
		}
	}
	notes := got["inbox-notes.service"]
	if notes.Suggested["enabled"] != true || notes.SuggestedName != "inbox-notes" || notes.Phase != core.PhaseRunning ||
		notes.Ref["scope"] != "user" || notes.Ref["unit"] != "inbox-notes.service" || notes.Title != "Notes sync" {
		t.Errorf("notes %+v", notes)
	}
	sec, _ := notes.Suggested["systemd"].(map[string]any)
	if sec["scope"] != "user" || sec["unit"] != "inbox-notes.service" {
		t.Errorf("suggested %v", notes.Suggested)
	}
	a := notes.Attributes
	if a["scope"] != "user" || a["unit_file_state"] != "enabled" || a["restart"] != "always" || !strings.HasPrefix(a["exec_start"], "/home/demo/notes/notes-sync") {
		t.Errorf("attributes %v", a)
	}
	backup := got["Inbox-Backup.service"]
	if backup.Suggested["enabled"] != false || backup.SuggestedName != "inbox-backup" || backup.Phase != core.PhaseStopped {
		t.Errorf("backup %+v", backup)
	}
	if got["inbox-tunnel@home.service"].SuggestedName != "inbox-tunnel-home" {
		t.Errorf("instance name %q", got["inbox-tunnel@home.service"].SuggestedName)
	}
	// Discovery only reads.
	for _, c := range f.User.Calls()[before:] {
		// Subscribe is part of connecting.
		if !slices.Contains(readMethods, c) && c != mListUnitFiles && c != mSubscribe {
			t.Errorf("discovery called %s", c)
		}
	}
	// Unreachable: a reason error with the cause.
	f.User.Down()
	_, err = p.Discover(context.Background())
	var re *core.ReasonError
	if !errors.As(err, &re) || re.Code != core.ReasonSystemdUnavailable {
		t.Fatalf("down: %v", err)
	}
}

func TestDiscoveryNotify(t *testing.T) {
	f, p := setup(t)
	var r recorder
	r.run(t, p)
	drain := func() {
		for {
			select {
			case <-p.DiscoveryChanges():
			case <-time.After(300 * time.Millisecond):
				return
			}
		}
	}
	drain()
	userUnit(f, systemdtest.Unit{Name: "new.service", ActiveState: "active"})
	select {
	case <-p.DiscoveryChanges():
	case <-time.After(2 * time.Second):
		t.Fatal("a new unit did not trigger discovery")
	}
}

func TestLogs(t *testing.T) {
	f, p := setup(t)
	userUnit(f, systemdtest.Unit{Name: "app.service", ActiveState: "active"})
	f.System.Add(systemdtest.Unit{Name: "cron.service", ActiveState: "active"})
	for i := 0; i < 5; i++ {
		f.User.Log("app.service", 6, fmt.Sprintf("line %d", i))
	}
	f.User.Log("app.service", 3, "boom")
	ctx := context.Background()
	r := ref("app", ScopeUser, "app.service")
	read := func(st core.LogStream) []core.LogLine {
		var out []core.LogLine
		for {
			l, err := st.Next(ctx)
			if err != nil {
				if !errors.Is(err, io.EOF) {
					t.Fatal(err)
				}
				return out
			}
			out = append(out, l)
		}
	}
	st, err := p.Logs(ctx, r, core.LogQuery{Tail: 3})
	if err != nil {
		t.Fatal(err)
	}
	lines := read(st)
	_ = st.Close()
	if len(lines) != 3 || lines[0].Text != "line 3" || lines[2].Text != "boom" || !lines[2].Error || lines[1].Error || lines[0].Time.IsZero() {
		t.Fatalf("tail: %+v", lines)
	}
	// Follow: new lines arrive.
	fctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st, err = p.Logs(fctx, r, core.LogQuery{Tail: 1, Follow: true})
	if err != nil {
		t.Fatal(err)
	}
	if l, err := st.Next(fctx); err != nil || l.Text != "boom" {
		t.Fatalf("follow tail: %+v %v", l, err)
	}
	f.User.Log("app.service", 6, "fresh")
	if l, err := st.Next(fctx); err != nil || l.Text != "fresh" {
		t.Fatalf("follow: %+v %v", l, err)
	}
	_ = st.Close()

	// Failures are logs_unavailable with a cause, never a server error.
	f.User.SetLogsFail("error")
	_, err = p.Logs(ctx, r, core.LogQuery{Tail: 10})
	if !core.IsCode(err, core.CodeLogsUnavailable) {
		t.Fatalf("journalctl failing: %v", err)
	}
	var ce *core.Error
	errors.As(err, &ce)
	if ce.Details["cause"] != logsFailed {
		t.Fatalf("cause %v", ce.Details)
	}
	f.User.SetLogsFail("")
	f.System.SetLogsFail("hint")
	for _, follow := range []bool{false, true} {
		_, err = p.Logs(ctx, ref("cron", ScopeSystem, "cron.service"), core.LogQuery{Tail: 10, Follow: follow})
		if !core.IsCode(err, core.CodeLogsUnavailable) || !errors.As(err, &ce) || ce.Details["cause"] != logsPermissionDenied {
			t.Fatalf("system journal without permission (follow %v): %v", follow, err)
		}
	}
	p.opts.Journalctl = filepath.Join(f.Dir, "no-journalctl")
	_, err = p.Logs(ctx, r, core.LogQuery{Tail: 10})
	if !core.IsCode(err, core.CodeLogsUnavailable) || !errors.As(err, &ce) || ce.Details["cause"] != logsJournalctlMissing {
		t.Fatalf("no journalctl: %v", err)
	}
}

func TestJournalArgs(t *testing.T) {
	since := time.Unix(1700000000, 0)
	cases := []struct {
		u    unitRef
		q    core.LogQuery
		want string
	}{
		{unitRef{ScopeUser, "a.service"}, core.LogQuery{Tail: 200}, "--user -u a.service -o json --no-pager -n 200"},
		{unitRef{ScopeUser, "a.service"}, core.LogQuery{Tail: 0, Follow: true}, "--user -u a.service -o json --no-pager -n 0 -f"},
		{unitRef{ScopeSystem, "cron.service"}, core.LogQuery{Tail: 5, Follow: true, Since: since}, "-u cron.service -o json --no-pager -n 5 -f --since @1700000000"},
	}
	for _, c := range cases {
		if got := strings.Join(journalArgs(c.u, c.q), " "); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

func TestParseJournalLine(t *testing.T) {
	now := func() time.Time { return time.Unix(5, 0) }
	cases := []struct {
		raw   string
		text  string
		error bool
		ok    bool
	}{
		{`{"MESSAGE":"hello","PRIORITY":"6","__REALTIME_TIMESTAMP":"1700000000000000"}`, "hello", false, true},
		{`{"MESSAGE":"bad","PRIORITY":"3","__REALTIME_TIMESTAMP":"1700000000000000"}`, "bad", true, true},
		{`{"MESSAGE":"crit","PRIORITY":"2"}`, "crit", true, true},
		{`{"MESSAGE":[104,105,255],"PRIORITY":"4"}`, "hi�", false, true},
		{`{"MESSAGE":null}`, "", false, true},
		{`not json`, "", false, false},
	}
	for _, c := range cases {
		l, ok := parseJournalLine([]byte(c.raw), now)
		if ok != c.ok || (ok && (l.Text != c.text || l.Error != c.error)) {
			t.Errorf("%s: got %+v %v", c.raw, l, ok)
		}
	}
	l, _ := parseJournalLine([]byte(`{"MESSAGE":"x","__REALTIME_TIMESTAMP":"1700000000000000"}`), now)
	if !l.Time.Equal(time.UnixMicro(1700000000000000)) {
		t.Errorf("time %v", l.Time)
	}
}

func TestStats(t *testing.T) {
	f, p := setup(t)
	userUnit(f, systemdtest.Unit{Name: "app.service", ActiveState: "active"})
	userUnit(f, systemdtest.Unit{Name: "idle.service", ActiveState: "inactive"})
	f.Tick()
	ctx := context.Background()
	r := ref("app", ScopeUser, "app.service")
	s1, err := p.Stats(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if s1.CPUSeconds <= 0 || s1.RSSBytes == 0 || s1.Processes != 2 {
		t.Fatalf("stats %+v", s1)
	}
	time.Sleep(50 * time.Millisecond)
	f.Tick()
	s2, err := p.Stats(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if s2.CPUSeconds <= s1.CPUSeconds || s2.CPUPercent <= 0 {
		t.Fatalf("second sample %+v", s2)
	}
	if _, err := p.Stats(ctx, ref("idle", ScopeUser, "idle.service")); err == nil {
		t.Fatal("stats of a stopped unit")
	}
	if _, err := readCgroup(f.CgroupDir(), "/../../etc"); err == nil {
		t.Fatal("a control group outside the root was read")
	}
}

func TestPreflight(t *testing.T) {
	f, p := setup(t)
	userUnit(f, systemdtest.Unit{Name: "app.service", ActiveState: "active"})
	ctx := context.Background()
	if w := p.Preflight(ctx, ref("a", ScopeUser, "app.service").Spec); len(w) != 0 {
		t.Fatalf("existing unit: %v", w)
	}
	if w := p.Preflight(ctx, ref("a", ScopeUser, "nope.service").Spec); len(w) != 1 || w[0].Code != core.ReasonUnitNotFound {
		t.Fatalf("missing unit: %v", w)
	}
}

// TestWhitelist runs everything the provider does and checks the fake
// systemd saw only whitelisted methods (ADR-0015, ADR-0018): read and
// control methods on both buses, the user list only on the user bus.
func TestWhitelist(t *testing.T) {
	if want := []string{
		"org.freedesktop.systemd1.Manager.GetUnit", "org.freedesktop.systemd1.Manager.LoadUnit",
		"org.freedesktop.systemd1.Manager.ListUnitsByPatterns", "org.freedesktop.DBus.Properties.Get", "org.freedesktop.DBus.Properties.GetAll",
	}; !slices.Equal(readMethods, want) {
		t.Fatalf("read whitelist changed: %v (update ADR-0015 first)", readMethods)
	}
	if want := []string{
		"org.freedesktop.systemd1.Manager.StartUnit", "org.freedesktop.systemd1.Manager.StopUnit", "org.freedesktop.systemd1.Manager.RestartUnit",
		"org.freedesktop.systemd1.Manager.EnableUnitFiles", "org.freedesktop.systemd1.Manager.DisableUnitFiles", "org.freedesktop.systemd1.Manager.Reload",
	}; !slices.Equal(controlMethods, want) {
		t.Fatalf("control whitelist changed: %v (update ADR-0018 first)", controlMethods)
	}
	if want := []string{
		"org.freedesktop.systemd1.Manager.ListUnitFilesByPatterns", "org.freedesktop.systemd1.Manager.Subscribe",
	}; !slices.Equal(userMethods, want) {
		t.Fatalf("user whitelist changed: %v (update ADR-0015 first)", userMethods)
	}
	if want := []string{"org.freedesktop.PolicyKit1.Authority.CheckAuthorization"}; !slices.Equal(systemMethods, want) {
		t.Fatalf("system whitelist changed: %v (update ADR-0018 first)", systemMethods)
	}
	if !slices.Equal(systemdtest.ReadMethods, readMethods) || !slices.Equal(systemdtest.ControlMethods, controlMethods) ||
		!slices.Equal(systemdtest.UserMethods, userMethods) {
		t.Fatal("the fake's whitelist differs from the provider's")
	}

	f, p := setup(t)
	f.Seed()
	f.Tick()
	var r recorder
	r.run(t, p)
	ctx := context.Background()
	u := ref("web", ScopeUser, "demo-sysd-web.service")
	s := ref("cron", ScopeSystem, "cron.service")
	for _, x := range []core.Ref{u, s} {
		if _, err := p.Observe(ctx, x); err != nil {
			t.Fatal(err)
		}
		_, _ = p.Stats(ctx, x)
		if st, err := p.Logs(ctx, x, core.LogQuery{Tail: 5}); err == nil {
			_ = st.Close()
		}
		_ = p.Preflight(ctx, x.Spec)
		_ = p.Start(ctx, x, core.StartOptions{})
		_ = p.Restart(ctx, x)
		_ = p.Stop(ctx, x, core.StopOptions{})
		_ = p.SetBoot(ctx, x, false)
		_ = p.SetBoot(ctx, x, true)
	}
	if _, err := p.Discover(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	// The guard itself: a member outside the whitelist is never sent.
	if _, err := p.system.call(ctx, managerPath, mSubscribe); err == nil {
		t.Fatal("Subscribe was allowed on the system bus")
	}
	if _, err := p.user.call(ctx, polkitPath, mCheckAuthorization); err == nil {
		t.Fatal("CheckAuthorization was allowed on the user bus")
	}
	if _, err := p.user.call(ctx, managerPath, ifaceManager+".KillUnit", "demo-sysd-web.service", "all", int32(9)); err == nil {
		t.Fatal("KillUnit was allowed")
	}
	userCalls, sysCalls := f.User.Calls(), f.System.Calls()
	if len(userCalls) == 0 || len(sysCalls) == 0 {
		t.Fatal("nothing was called")
	}
	for _, c := range userCalls {
		if !slices.Contains(readMethods, c) && !slices.Contains(controlMethods, c) && !slices.Contains(userMethods, c) {
			t.Errorf("user bus: %s is not whitelisted", c)
		}
	}
	for _, c := range sysCalls {
		if !slices.Contains(readMethods, c) && !slices.Contains(controlMethods, c) {
			t.Errorf("system bus: %s is not whitelisted", c)
		}
	}
	for _, m := range append(slices.Clone(userMethods), controlMethods...) {
		if !slices.Contains(userCalls, m) {
			t.Errorf("the exercise never called %s on the user bus", m)
		}
	}
	if v := append(f.User.Violations(), f.System.Violations()...); len(v) > 0 {
		t.Fatalf("violations: %v", v)
	}
}

func TestDefaultBusForbiddenInTests(t *testing.T) {
	p := New(Options{SelfCgroup: func() (string, error) { return "", nil }})
	defer p.Close()
	defer func() {
		if recover() == nil {
			t.Fatal("dialling the real user bus did not panic")
		}
	}()
	_, _ = p.Observe(context.Background(), ref("a", ScopeUser, "a.service"))
}

// TestOwnsProcess: a process in a running unit's control group (or below
// it) belongs to the unit; other cgroups and stopped units do not
// (SPEC-0008, GPU memory by service).
func TestOwnsProcess(t *testing.T) {
	f, p := setup(t)
	userUnit(f, systemdtest.Unit{Name: "tts.service", ActiveState: "active"})
	userUnit(f, systemdtest.Unit{Name: "idle.service", ActiveState: "inactive"})
	ctx := context.Background()
	cg := fmt.Sprintf("/user.slice/user-%d.slice/user@%d.service/app.slice/tts.service", os.Getuid(), os.Getuid())
	r := ref("tts", ScopeUser, "tts.service")
	var owner core.ProcessOwner = p
	cases := []struct {
		cgroup string
		want   bool
	}{
		{cg, true},
		{cg + "/worker", true},
		{cg + "x", false},
		{"/system.slice/other.service", false},
		{"", false},
	}
	for _, c := range cases {
		if got := owner.OwnsProcess(ctx, r, core.ProcessInfo{PID: 4242, Cgroup: c.cgroup}); got != c.want {
			t.Errorf("cgroup %q: %v, want %v", c.cgroup, got, c.want)
		}
	}
	if owner.OwnsProcess(ctx, ref("idle", ScopeUser, "idle.service"), core.ProcessInfo{PID: 1, Cgroup: cg}) {
		t.Error("a stopped unit owns nothing")
	}
	if cgroupContains("/", "/system.slice/x.service") || cgroupContains("", "/x") {
		t.Error("the root cgroup must not own everything")
	}
}
