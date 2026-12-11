// Package systemdtest is a fake systemd for the systemd provider's tests
// and the fake-systemd development tool. It serves the subset of the
// org.freedesktop.systemd1 Manager, Unit and Service interfaces the
// provider uses, on a private dbus-daemon (never the real session or
// system bus). Every method call is recorded; a call outside the
// whitelist of ADR-0015 and ADR-0018 (or a user-only method on the system
// scope) is recorded as a violation and refused, which is how the tests
// prove the provider's method whitelist. The system scope refuses control
// methods with AccessDenied unless SetDenyControl(false), as systemd does
// for an account polkit does not allow. Units carry a fake secret in their
// environment, which the fake never serves, so tests can assert it never
// leaves the provider.
package systemdtest

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

// D-Bus names.
const (
	BusName      = "org.freedesktop.systemd1"
	ManagerPath  = dbus.ObjectPath("/org/freedesktop/systemd1")
	IfaceManager = "org.freedesktop.systemd1.Manager"
	IfaceUnit    = "org.freedesktop.systemd1.Unit"
	IfaceService = "org.freedesktop.systemd1.Service"
	IfaceProps   = "org.freedesktop.DBus.Properties"
)

// Scopes.
const (
	ScopeUser   = "user"
	ScopeSystem = "system"
)

// Secret is the fake secret in every seeded unit's environment.
const Secret = "fake-secret-5d2e8b17-not-a-real-key"

// ReadMethods and ControlMethods are allowed on both scopes; UserMethods
// only on the user scope (ADR-0015, ADR-0018).
var (
	ReadMethods = []string{IfaceManager + ".GetUnit", IfaceManager + ".LoadUnit", IfaceManager + ".ListUnitsByPatterns",
		IfaceProps + ".Get", IfaceProps + ".GetAll"}
	ControlMethods = []string{IfaceManager + ".StartUnit", IfaceManager + ".StopUnit", IfaceManager + ".RestartUnit",
		IfaceManager + ".EnableUnitFiles", IfaceManager + ".DisableUnitFiles", IfaceManager + ".Reload"}
	UserMethods = []string{IfaceManager + ".ListUnitFilesByPatterns", IfaceManager + ".Subscribe"}
)

// Unit is a fake service unit. Fields mirror systemd's properties.
type Unit struct {
	Name          string
	Description   string
	ActiveState   string // active, inactive, failed, activating, deactivating, reloading
	SubState      string // running, dead, failed, auto-restart, start, stop, exited
	Result        string // success, exit-code, signal, ...
	MainPID       uint32
	StartedAt     time.Time
	ExitedAt      time.Time
	ExecMainCode  int32 // 1 exited, 2 killed
	ExecMainCodeS int32 // ExecMainStatus
	NRestarts     uint32
	UnitFileState string // enabled, disabled, static, ...
	FragmentPath  string
	Restart       string // no, always, on-failure, ...
	ExecStart     []string
	Environment   []string
	// NoInstall: the unit has no [Install] section (enable does nothing).
	NoInstall bool
	// FailStart: the next start job fails (the unit ends failed).
	FailStart bool
	// Unloaded: systemd has unloaded the unit (GetUnit fails, LoadUnit
	// loads it again).
	Unloaded bool
	// Template: a template unit file (foo@.service); never loaded.
	Template bool
}

func (u *Unit) controlGroup(scope string) string {
	if u.ActiveState != "active" && u.ActiveState != "reloading" && u.ActiveState != "deactivating" {
		return ""
	}
	if scope == ScopeSystem {
		return "/system.slice/" + u.Name
	}
	return fmt.Sprintf("/user.slice/user-%d.slice/user@%d.service/app.slice/%s", os.Getuid(), os.Getuid(), u.Name)
}

// LogEntry is one fake journal record.
type LogEntry struct {
	Time     time.Time
	Priority int
	Message  string
}

// Server is the fake systemd manager of one scope.
type Server struct {
	scope  string
	daemon *Daemon

	mu sync.Mutex
	// jobDelay is the time each job step takes (default 20ms).
	jobDelay time.Duration
	// signalBeforeReply makes jobs finish (and send JobRemoved) before
	// the method reply, as a reordering test.
	signalBeforeReply bool
	// gc: unload an inactive unit shortly after it was loaded, as systemd
	// does for units nobody references.
	gc bool
	// cgroupRoot, when set, gets cpu.stat, memory.current and
	// cgroup.procs for every running unit, updated on Tick.
	cgroupRoot  string
	onViolation func(msg string)
	conn        *dbus.Conn
	units       map[string]*Unit
	calls       []string
	violations  []string
	subscribers map[string]bool
	jobSeq      uint32
	pidSeq      uint32
	logs        map[string][]LogEntry
	followers   map[string][]chan LogEntry
	logsFail    string // "", error, permission, hint
	flapping    map[string]bool
	// failStarts marks units whose every start job fails (the watchdog's
	// "does not come back" case).
	failStarts map[string]bool
	cpu        map[string]uint64
	ticks      int
	allowed    map[string]bool
	control    map[string]bool
	// denyControl refuses control methods with AccessDenied (the system
	// scope's default: the panel's account is not root and polkit does
	// not allow it).
	denyControl bool
}

// New creates a fake for scope serving on the bus d (it connects at once).
func New(scope string, d *Daemon) (*Server, error) {
	s := &Server{scope: scope, daemon: d, jobDelay: 20 * time.Millisecond, units: map[string]*Unit{}, subscribers: map[string]bool{},
		logs: map[string][]LogEntry{}, followers: map[string][]chan LogEntry{}, flapping: map[string]bool{}, cpu: map[string]uint64{},
		failStarts: map[string]bool{},
		allowed:    map[string]bool{}, control: map[string]bool{}, pidSeq: 40000}
	if scope == ScopeSystem {
		s.pidSeq = 30000
		s.denyControl = true
	}
	for _, m := range ReadMethods {
		s.allowed[m] = true
	}
	for _, m := range ControlMethods {
		s.allowed[m] = true
		s.control[m] = true
	}
	if scope == ScopeUser {
		for _, m := range UserMethods {
			s.allowed[m] = true
		}
	}
	return s, s.connect()
}

// Behaviour knobs; safe to change while the fake serves.

// SetJobDelay sets the time each job step takes (default 20ms).
func (s *Server) SetJobDelay(d time.Duration) { s.mu.Lock(); s.jobDelay = d; s.mu.Unlock() }

// SetSignalBeforeReply makes jobs finish and send JobRemoved before the
// method reply (a reordering test).
func (s *Server) SetSignalBeforeReply(on bool) { s.mu.Lock(); s.signalBeforeReply = on; s.mu.Unlock() }

// SetDenyControl makes control methods fail with AccessDenied (on by
// default for the system scope).
func (s *Server) SetDenyControl(on bool) { s.mu.Lock(); s.denyControl = on; s.mu.Unlock() }

// SetGC makes the fake unload inactive units shortly after they were
// loaded, as systemd does for units nobody references.
func (s *Server) SetGC(on bool) { s.mu.Lock(); s.gc = on; s.mu.Unlock() }

// SetCgroupRoot makes Tick write cpu.stat, memory.current and
// cgroup.procs of every running unit under dir.
func (s *Server) SetCgroupRoot(dir string) { s.mu.Lock(); s.cgroupRoot = dir; s.mu.Unlock() }

// OnViolation sets a callback told about every violation as it happens.
func (s *Server) OnViolation(f func(msg string)) { s.mu.Lock(); s.onViolation = f; s.mu.Unlock() }

// Scope is the fake's scope.
func (s *Server) Scope() string { return s.scope }

// Address is the bus address the provider should use.
func (s *Server) Address() string { return s.daemon.Address() }

func (s *Server) connect() error {
	conn, err := dbus.Connect(s.daemon.Address(), dbus.WithHandler(handler{s}))
	if err != nil {
		return fmt.Errorf("fake systemd: connect: %w", err)
	}
	reply, err := conn.RequestName(BusName, dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		_ = conn.Close()
		return fmt.Errorf("fake systemd: request name: %v (%v)", err, reply)
	}
	s.mu.Lock()
	s.conn = conn
	s.subscribers = map[string]bool{}
	s.mu.Unlock()
	return nil
}

// Close disconnects the fake (the daemon is the caller's).
func (s *Server) Close() {
	s.mu.Lock()
	c := s.conn
	s.conn = nil
	for _, fs := range s.followers {
		for _, ch := range fs {
			close(ch)
		}
	}
	s.followers = map[string][]chan LogEntry{}
	s.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

// Down stops the bus: every connection drops (unit state is kept).
func (s *Server) Down() {
	s.mu.Lock()
	c := s.conn
	s.conn = nil
	s.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
	s.daemon.Stop()
}

// Up restarts the bus and reconnects the fake manager.
func (s *Server) Up() error {
	if err := s.daemon.Start(); err != nil {
		return err
	}
	return s.connect()
}

// IsUp reports whether the bus runs.
func (s *Server) IsUp() bool { return s.daemon.Running() }

// Calls returns the recorded method calls (interface.member).
func (s *Server) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

// CountCalls counts calls of one member.
func (s *Server) CountCalls(member string) int {
	n := 0
	for _, c := range s.Calls() {
		if c == member {
			n++
		}
	}
	return n
}

// Violations returns the recorded violations.
func (s *Server) Violations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.violations...)
}

// --- units ------------------------------------------------------------------

// Escape encodes a unit name into an object path label like systemd.
func Escape(name string) string {
	if name == "" {
		return "_"
	}
	var b strings.Builder
	for i := 0; i < len(name); i++ {
		c := name[i]
		alpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		digit := c >= '0' && c <= '9'
		if alpha || (digit && i > 0) {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "_%02x", c)
		}
	}
	return b.String()
}

// UnitPath is the object path of a unit.
func UnitPath(name string) dbus.ObjectPath {
	return dbus.ObjectPath("/org/freedesktop/systemd1/unit/" + Escape(name))
}

func (s *Server) unitByPath(p dbus.ObjectPath) (*Unit, string) {
	for n, u := range s.units {
		if UnitPath(n) == p {
			return u, n
		}
	}
	name := ""
	// A not-found stub: decode the label back for the reply.
	label := strings.TrimPrefix(string(p), "/org/freedesktop/systemd1/unit/")
	var b strings.Builder
	for i := 0; i < len(label); i++ {
		if label[i] == '_' && i+2 < len(label) {
			var c byte
			if _, err := fmt.Sscanf(label[i+1:i+3], "%02x", &c); err == nil {
				b.WriteByte(c)
				i += 2
				continue
			}
		}
		b.WriteByte(label[i])
	}
	name = b.String()
	return nil, name
}

// Add adds (or replaces) a unit and announces it.
func (s *Server) Add(u Unit) {
	if u.ActiveState == "" {
		u.ActiveState, u.SubState = "inactive", "dead"
	}
	if u.SubState == "" {
		u.SubState = map[string]string{"active": "running", "inactive": "dead", "failed": "failed", "activating": "start", "deactivating": "stop"}[u.ActiveState]
	}
	if u.Result == "" {
		u.Result = "success"
	}
	if u.UnitFileState == "" {
		u.UnitFileState = "disabled"
	}
	if u.Restart == "" {
		u.Restart = "no"
	}
	if len(u.ExecStart) == 0 {
		u.ExecStart = []string{"/usr/bin/fake-service", "--name=" + u.Name}
	}
	if u.Environment == nil {
		u.Environment = []string{"ELYSIAN_FAKE_SECRET=" + Secret}
	}
	s.mu.Lock()
	if u.ActiveState == "active" && u.MainPID == 0 {
		s.pidSeq++
		u.MainPID = s.pidSeq
	}
	if u.ActiveState == "active" && u.StartedAt.IsZero() {
		u.StartedAt = time.Now().Add(-time.Minute)
	}
	c := u
	s.units[u.Name] = &c
	s.mu.Unlock()
	if !u.Template && !u.Unloaded {
		s.emit(ManagerPath, IfaceManager+".UnitNew", u.Name, UnitPath(u.Name))
		s.changed(u.Name)
	}
}

// Get returns a copy of a unit.
func (s *Server) Get(name string) (Unit, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.units[name]
	if !ok {
		return Unit{}, false
	}
	return *u, true
}

// Names lists the unit names.
func (s *Server) Names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.units))
	for n := range s.units {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Remove deletes a unit (its file is gone and systemd reloaded): it is
// not found afterwards.
func (s *Server) Remove(name string) {
	s.mu.Lock()
	_, ok := s.units[name]
	delete(s.units, name)
	delete(s.flapping, name)
	s.mu.Unlock()
	if ok {
		s.clearCgroup(name)
		s.emit(ManagerPath, IfaceManager+".UnitRemoved", name, UnitPath(name))
	}
}

// Mutate changes a unit and announces the change (PropertiesChanged).
func (s *Server) Mutate(name string, f func(u *Unit)) error {
	s.mu.Lock()
	u, ok := s.units[name]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("unit %s does not exist", name)
	}
	f(u)
	reloaded := false
	if u.Unloaded && u.ActiveState != "inactive" {
		// Starting a unit loads it (systemd says UnitNew).
		u.Unloaded, reloaded = false, true
	}
	if u.ActiveState == "active" && u.MainPID == 0 {
		s.pidSeq++
		u.MainPID = s.pidSeq
		u.StartedAt = time.Now()
	}
	if u.ActiveState != "active" && u.ActiveState != "reloading" && u.ActiveState != "deactivating" {
		u.MainPID = 0
	}
	s.mu.Unlock()
	if reloaded {
		s.emit(ManagerPath, IfaceManager+".UnitNew", name, UnitPath(name))
	}
	s.changed(name)
	return nil
}

// SetState changes the active state from outside (systemctl elsewhere).
func (s *Server) SetState(name, active string) error {
	return s.Mutate(name, func(u *Unit) {
		u.ActiveState = active
		u.SubState = map[string]string{"active": "running", "inactive": "dead", "failed": "failed", "activating": "start", "deactivating": "stop", "reloading": "reload"}[active]
		switch active {
		case "inactive":
			u.Result = "success"
			u.ExitedAt = time.Now()
		case "active":
			u.Result = "success"
			u.MainPID = 0
		}
	})
}

// Fail makes a unit fail with an exit code.
func (s *Server) Fail(name string, code int32) error {
	s.mu.Lock()
	delete(s.flapping, name)
	s.mu.Unlock()
	return s.Mutate(name, func(u *Unit) {
		u.ActiveState, u.SubState, u.Result = "failed", "failed", "exit-code"
		u.ExecMainCode, u.ExecMainCodeS, u.ExitedAt = 1, code, time.Now()
	})
}

// SetBoot changes the unit file state from outside (systemctl enable).
func (s *Server) SetBoot(name, state string) error {
	return s.Mutate(name, func(u *Unit) { u.UnitFileState = state })
}

// FailStartsEveryTime makes every start job of a unit fail (on true) or
// restores normal behaviour (on false). The one-shot Unit.FailStart covers
// a single failed start.
func (s *Server) FailStartsEveryTime(name string, on bool) {
	s.mu.Lock()
	s.failStarts[name] = on
	s.mu.Unlock()
}

// Flap turns a restart loop on or off: each Tick the unit crashes and
// systemd restarts it (NRestarts rises).
func (s *Server) Flap(name string, on bool) {
	s.mu.Lock()
	s.flapping[name] = on
	s.mu.Unlock()
}

// FlapStep advances a flapping unit by one step: running → auto-restart
// (NRestarts+1) → running.
func (s *Server) FlapStep(name string) error {
	u, ok := s.Get(name)
	if !ok {
		return fmt.Errorf("unit %s does not exist", name)
	}
	if u.SubState == "auto-restart" {
		return s.Mutate(name, func(u *Unit) {
			u.ActiveState, u.SubState, u.Result, u.MainPID = "active", "running", "success", 0
		})
	}
	return s.Mutate(name, func(u *Unit) {
		u.ActiveState, u.SubState, u.Result = "activating", "auto-restart", "exit-code"
		u.ExecMainCode, u.ExecMainCodeS, u.ExitedAt = 1, 1, time.Now()
		u.NRestarts++
	})
}

// Tick drives flapping units, writes a log line for every running unit
// and updates the cgroup files.
func (s *Server) Tick() {
	s.mu.Lock()
	s.ticks++
	n := s.ticks
	var flap, running []string
	for name, on := range s.flapping {
		if on {
			flap = append(flap, name)
		}
	}
	for name, u := range s.units {
		if u.ActiveState == "active" {
			running = append(running, name)
		}
	}
	s.mu.Unlock()
	for _, name := range flap {
		_ = s.FlapStep(name)
	}
	sort.Strings(running)
	for _, name := range running {
		if n%5 == 0 {
			s.Log(name, 3, fmt.Sprintf("%s: error: tick %d could not reach the upstream", name, n))
		} else {
			s.Log(name, 6, fmt.Sprintf("%s: tick %d", name, n))
		}
	}
	s.writeCgroups()
}

// --- signals ----------------------------------------------------------------

// emit sends a signal to subscribers (systemd only signals clients that
// called Subscribe).
func (s *Server) emit(p dbus.ObjectPath, name string, values ...any) {
	s.mu.Lock()
	subscribed := len(s.subscribers) > 0
	s.mu.Unlock()
	if subscribed {
		s.emitAlways(p, name, values...)
	}
}

// emitAlways sends a signal whether or not anyone subscribed: systemd
// sends JobRemoved to the client that queued the job in any case.
func (s *Server) emitAlways(p dbus.ObjectPath, name string, values ...any) {
	s.mu.Lock()
	c := s.conn
	s.mu.Unlock()
	if c != nil {
		_ = c.Emit(p, name, values...)
	}
}

// changed announces a unit's new properties.
func (s *Server) changed(name string) {
	s.mu.Lock()
	u, ok := s.units[name]
	var unitProps, svcProps map[string]dbus.Variant
	if ok {
		unitProps = map[string]dbus.Variant{"ActiveState": dbus.MakeVariant(u.ActiveState), "SubState": dbus.MakeVariant(u.SubState)}
		svcProps = map[string]dbus.Variant{"MainPID": dbus.MakeVariant(u.MainPID), "Result": dbus.MakeVariant(u.Result)}
	}
	s.mu.Unlock()
	if !ok {
		return
	}
	s.emit(UnitPath(name), IfaceProps+".PropertiesChanged", IfaceUnit, unitProps, []string{})
	s.emit(UnitPath(name), IfaceProps+".PropertiesChanged", IfaceService, svcProps, []string{})
}

// --- the D-Bus handler -------------------------------------------------------

type handler struct{ s *Server }

func (h handler) LookupObject(p dbus.ObjectPath) (dbus.ServerObject, bool) {
	return object{s: h.s, path: p}, true
}

type object struct {
	s    *Server
	path dbus.ObjectPath
}

func (o object) LookupInterface(name string) (dbus.Interface, bool) {
	return iface{o: o, name: name}, true
}

type iface struct {
	o    object
	name string
}

func (i iface) LookupMethod(name string) (dbus.Method, bool) {
	return &method{s: i.o.s, path: i.o.path, iface: i.name, member: name}, true
}

// method is one call: DecodeArguments keeps the raw message, Call serves it.
type method struct {
	s      *Server
	path   dbus.ObjectPath
	iface  string
	member string
	sender string
	body   []any
}

func (m *method) DecodeArguments(_ *dbus.Conn, sender string, msg *dbus.Message, _ []any) ([]any, error) {
	m.sender, m.body = sender, msg.Body
	return nil, nil
}
func (m *method) NumArguments() int          { return 0 }
func (m *method) NumReturns() int            { return 0 }
func (m *method) ArgumentValue(int) any      { return nil }
func (m *method) ReturnValue(int) any        { return nil }
func (m *method) Call(...any) ([]any, error) { return m.s.serve(m) }

func dbusErr(name, format string, args ...any) *dbus.Error {
	return dbus.NewError(name, []any{fmt.Sprintf(format, args...)})
}

func (s *Server) violation(msg string) {
	s.mu.Lock()
	s.violations = append(s.violations, msg)
	cb := s.onViolation
	s.mu.Unlock()
	if cb != nil {
		cb(msg)
	}
}

func (s *Server) serve(m *method) ([]any, error) {
	full := m.iface + "." + m.member
	s.mu.Lock()
	s.calls = append(s.calls, full)
	allowed := s.allowed[full]
	denied := s.control[full] && s.denyControl
	s.mu.Unlock()
	if !allowed {
		s.violation(fmt.Sprintf("%s: %s on %s (not allowed on the %s bus)", s.scope, full, m.path, s.scope))
		return nil, dbusErr("org.freedesktop.DBus.Error.UnknownMethod", "%s is not available in the fake systemd", full)
	}
	if denied {
		return nil, dbusErr("org.freedesktop.DBus.Error.AccessDenied", "Access denied")
	}
	var a args = m.body
	switch full {
	case IfaceManager + ".Subscribe":
		s.mu.Lock()
		s.subscribers[m.sender] = true
		s.mu.Unlock()
		return nil, nil
	case IfaceManager + ".GetUnit":
		name := a.str(0)
		s.mu.Lock()
		u, ok := s.units[name]
		loaded := ok && !u.Unloaded && !u.Template
		s.mu.Unlock()
		if !loaded {
			return nil, dbusErr("org.freedesktop.systemd1.NoSuchUnit", "Unit %s not loaded.", name)
		}
		return []any{UnitPath(name)}, nil
	case IfaceManager + ".LoadUnit":
		return s.load(a.str(0))
	case IfaceManager + ".ListUnitsByPatterns":
		return []any{s.listUnits(a.strs(0), a.strs(1))}, nil
	case IfaceManager + ".ListUnitFilesByPatterns":
		return []any{s.listUnitFiles(a.strs(1))}, nil
	case IfaceManager + ".StartUnit", IfaceManager + ".StopUnit", IfaceManager + ".RestartUnit":
		return s.job(m.member, a.str(0))
	case IfaceManager + ".EnableUnitFiles":
		return s.enable(a.strs(0), true)
	case IfaceManager + ".DisableUnitFiles":
		return s.enable(a.strs(0), false)
	case IfaceManager + ".Reload":
		for _, n := range s.Names() {
			s.changed(n)
		}
		return nil, nil
	case IfaceProps + ".Get":
		all, err := s.props(m.path, a.str(0))
		if err != nil {
			return nil, err
		}
		v, ok := all[a.str(1)]
		if !ok {
			return nil, dbusErr("org.freedesktop.DBus.Error.UnknownProperty", "unknown property %s", a.str(1))
		}
		return []any{v}, nil
	case IfaceProps + ".GetAll":
		all, err := s.props(m.path, a.str(0))
		if err != nil {
			return nil, err
		}
		return []any{all}, nil
	}
	s.violation("unhandled " + full)
	return nil, dbusErr("org.freedesktop.DBus.Error.UnknownMethod", "%s", full)
}

type args []any

func (a args) str(i int) string {
	if i < len(a) {
		s, _ := a[i].(string)
		return s
	}
	return ""
}

func (a args) strs(i int) []string {
	if i < len(a) {
		s, _ := a[i].([]string)
		return s
	}
	return nil
}

func (s *Server) load(name string) ([]any, error) {
	s.mu.Lock()
	u, ok := s.units[name]
	wasUnloaded := ok && u.Unloaded
	if ok {
		u.Unloaded = false
	}
	inactive := ok && u.ActiveState == "inactive"
	gc := s.gc
	s.mu.Unlock()
	if wasUnloaded {
		s.emit(ManagerPath, IfaceManager+".UnitNew", name, UnitPath(name))
		s.changed(name)
	}
	if gc && inactive {
		go func() {
			time.Sleep(5 * time.Millisecond)
			s.mu.Lock()
			u, ok := s.units[name]
			unload := ok && !u.Unloaded && u.ActiveState == "inactive"
			if unload {
				u.Unloaded = true
			}
			s.mu.Unlock()
			if unload {
				s.emit(ManagerPath, IfaceManager+".UnitRemoved", name, UnitPath(name))
			}
		}()
	}
	return []any{UnitPath(name)}, nil
}

// unitListEntry is a(ssssssouso).
type unitListEntry struct {
	Name, Description, LoadState, ActiveState, SubState, Following string
	Path                                                           dbus.ObjectPath
	JobID                                                          uint32
	JobType                                                        string
	JobPath                                                        dbus.ObjectPath
}

func match(patterns []string, name string) bool {
	if len(patterns) == 0 {
		return true
	}
	for _, p := range patterns {
		if ok, _ := path.Match(p, name); ok {
			return true
		}
	}
	return false
}

func (s *Server) listUnits(_ []string, patterns []string) []unitListEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []unitListEntry{}
	for n, u := range s.units {
		if u.Template || u.Unloaded || !match(patterns, n) {
			continue
		}
		out = append(out, unitListEntry{Name: n, Description: u.Description, LoadState: "loaded", ActiveState: u.ActiveState,
			SubState: u.SubState, Path: UnitPath(n), JobPath: "/"})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

type unitFileEntry struct{ Path, State string }

func (s *Server) listUnitFiles(patterns []string) []unitFileEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []unitFileEntry{}
	for n, u := range s.units {
		if u.FragmentPath == "" || !match(patterns, n) {
			continue
		}
		// Instances share their template's file; only templates and
		// plain units have entries of their own.
		if strings.Contains(n, "@") && !u.Template {
			continue
		}
		out = append(out, unitFileEntry{Path: u.FragmentPath, State: u.UnitFileState})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func (s *Server) job(member, name string) ([]any, error) {
	s.mu.Lock()
	u, ok := s.units[name]
	if !ok || u.Template {
		s.mu.Unlock()
		return nil, dbusErr("org.freedesktop.systemd1.NoSuchUnit", "Unit %s not found.", name)
	}
	u.Unloaded = false
	s.jobSeq++
	id := s.jobSeq
	delay := s.jobDelay
	before := s.signalBeforeReply
	s.mu.Unlock()
	jp := dbus.ObjectPath(fmt.Sprintf("/org/freedesktop/systemd1/job/%d", id))
	run := func(wait time.Duration) {
		result := s.runJob(member, name, wait)
		s.emitAlways(ManagerPath, IfaceManager+".JobRemoved", id, jp, name, result)
	}
	if before {
		run(0)
	} else {
		go run(delay)
	}
	return []any{jp}, nil
}

// runJob moves a unit through a start, stop or restart and returns the
// job result.
func (s *Server) runJob(member, name string, delay time.Duration) string {
	step := func(f func(u *Unit)) bool {
		if delay > 0 {
			time.Sleep(delay)
		}
		return s.Mutate(name, f) == nil
	}
	stop := func() bool {
		u, ok := s.Get(name)
		if !ok {
			return false
		}
		if u.ActiveState == "inactive" || u.ActiveState == "failed" {
			return true
		}
		s.Flap(name, false)
		return step(func(u *Unit) { u.ActiveState, u.SubState = "deactivating", "stop" }) &&
			step(func(u *Unit) {
				u.ActiveState, u.SubState, u.Result, u.ExitedAt = "inactive", "dead", "success", time.Now()
				u.ExecMainCode, u.ExecMainCodeS = 1, 0
			})
	}
	start := func() string {
		u, ok := s.Get(name)
		if !ok {
			return "failed"
		}
		if u.ActiveState == "active" {
			return "done"
		}
		if !step(func(u *Unit) { u.ActiveState, u.SubState = "activating", "start" }) {
			return "failed"
		}
		s.mu.Lock()
		fail := s.units[name] != nil && (s.units[name].FailStart || s.failStarts[name])
		if fail && s.units[name] != nil {
			s.units[name].FailStart = false
		}
		s.mu.Unlock()
		if fail {
			step(func(u *Unit) {
				u.ActiveState, u.SubState, u.Result = "failed", "failed", "exit-code"
				u.ExecMainCode, u.ExecMainCodeS, u.ExitedAt = 1, 1, time.Now()
			})
			return "failed"
		}
		if !step(func(u *Unit) {
			u.ActiveState, u.SubState, u.Result, u.MainPID = "active", "running", "success", 0
		}) {
			return "failed"
		}
		return "done"
	}
	switch member {
	case "StopUnit":
		if stop() {
			return "done"
		}
		return "failed"
	case "RestartUnit":
		if !stop() {
			return "failed"
		}
		return start()
	}
	return start()
}

// fileChange is a(sss).
type fileChange struct{ Type, Filename, Destination string }

func (s *Server) enable(names []string, on bool) ([]any, error) {
	changes := []fileChange{}
	carries := false
	for _, n := range names {
		s.mu.Lock()
		u, ok := s.units[n]
		if !ok {
			s.mu.Unlock()
			return nil, dbusErr("org.freedesktop.DBus.Error.FileNotFound", "Unit file %s does not exist.", n)
		}
		wants := filepath.Join(filepath.Dir(u.FragmentPath), "default.target.wants", n)
		switch {
		case u.NoInstall:
		case on && u.UnitFileState != "enabled":
			carries = true
			u.UnitFileState = "enabled"
			changes = append(changes, fileChange{"symlink", wants, u.FragmentPath})
		case on:
			carries = true
		case !on && u.UnitFileState == "enabled":
			u.UnitFileState = "disabled"
			changes = append(changes, fileChange{"unlink", wants, ""})
		}
		s.mu.Unlock()
	}
	if on {
		return []any{carries, changes}, nil
	}
	return []any{changes}, nil
}

// execEntry is one ExecStart entry, a(sasbttttuii).
type execEntry struct {
	Path                                 string
	Args                                 []string
	IgnoreErrors                         bool
	StartRT, StartMono, ExitRT, ExitMono uint64
	PID                                  uint32
	Code, Status                         int32
}

func usec(t time.Time) uint64 {
	if t.IsZero() {
		return 0
	}
	return uint64(t.UnixMicro())
}

// props returns a unit's (or the manager's) properties of one interface.
// The environment is never among them.
func (s *Server) props(p dbus.ObjectPath, iface string) (map[string]dbus.Variant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p == ManagerPath {
		if iface != IfaceManager {
			return nil, dbusErr("org.freedesktop.DBus.Error.UnknownInterface", "unknown interface %s", iface)
		}
		return map[string]dbus.Variant{"Version": dbus.MakeVariant("249 (fake)")}, nil
	}
	u, name := s.unitByPath(p)
	if u == nil {
		// systemd answers for a unit without a file with a not-found stub.
		switch iface {
		case IfaceUnit:
			return map[string]dbus.Variant{"Id": dbus.MakeVariant(name), "Description": dbus.MakeVariant(name),
				"LoadState": dbus.MakeVariant("not-found"), "ActiveState": dbus.MakeVariant("inactive"), "SubState": dbus.MakeVariant("dead"),
				"UnitFileState": dbus.MakeVariant(""), "FragmentPath": dbus.MakeVariant("")}, nil
		default:
			return map[string]dbus.Variant{}, nil
		}
	}
	switch iface {
	case IfaceUnit:
		return map[string]dbus.Variant{"Id": dbus.MakeVariant(u.Name), "Description": dbus.MakeVariant(u.Description),
			"LoadState": dbus.MakeVariant("loaded"), "ActiveState": dbus.MakeVariant(u.ActiveState), "SubState": dbus.MakeVariant(u.SubState),
			"UnitFileState": dbus.MakeVariant(u.UnitFileState), "FragmentPath": dbus.MakeVariant(u.FragmentPath)}, nil
	case IfaceService:
		cmd := execEntry{Path: u.ExecStart[0], Args: u.ExecStart, StartRT: usec(u.StartedAt), PID: u.MainPID}
		return map[string]dbus.Variant{"Result": dbus.MakeVariant(u.Result), "MainPID": dbus.MakeVariant(u.MainPID),
			"ExecMainStartTimestamp": dbus.MakeVariant(usec(u.StartedAt)), "ExecMainExitTimestamp": dbus.MakeVariant(usec(u.ExitedAt)),
			"ExecMainCode": dbus.MakeVariant(u.ExecMainCode), "ExecMainStatus": dbus.MakeVariant(u.ExecMainCodeS),
			"NRestarts": dbus.MakeVariant(u.NRestarts), "ControlGroup": dbus.MakeVariant(u.controlGroup(s.scope)),
			"Restart": dbus.MakeVariant(u.Restart), "ExecStart": dbus.MakeVariant([]execEntry{cmd})}, nil
	}
	return nil, dbusErr("org.freedesktop.DBus.Error.UnknownInterface", "unknown interface %s", iface)
}

// --- cgroups ------------------------------------------------------------------

func (s *Server) writeCgroups() {
	s.mu.Lock()
	root := s.cgroupRoot
	if root == "" {
		s.mu.Unlock()
		return
	}
	type w struct {
		dir string
		cpu uint64
		pid uint32
	}
	var todo []w
	for n, u := range s.units {
		cg := u.controlGroup(s.scope)
		if cg == "" {
			continue
		}
		s.cpu[n] += 150000 + uint64(len(n))*20000 // ~15-20% of a core per 1s tick
		todo = append(todo, w{dir: filepath.Join(root, cg), cpu: s.cpu[n], pid: u.MainPID})
	}
	s.mu.Unlock()
	for _, x := range todo {
		_ = os.MkdirAll(x.dir, 0o755)
		_ = os.WriteFile(filepath.Join(x.dir, "cpu.stat"), fmt.Appendf(nil, "usage_usec %d\nuser_usec %d\nsystem_usec %d\n", x.cpu, x.cpu*3/4, x.cpu/4), 0o644)
		_ = os.WriteFile(filepath.Join(x.dir, "memory.current"), fmt.Appendf(nil, "%d\n", 48<<20+uint64(x.pid%17)<<20), 0o644)
		_ = os.WriteFile(filepath.Join(x.dir, "cgroup.procs"), fmt.Appendf(nil, "%d\n%d\n", x.pid, x.pid+1), 0o644)
	}
}

func (s *Server) clearCgroup(name string) {
	s.mu.Lock()
	root := s.cgroupRoot
	s.mu.Unlock()
	if root == "" {
		return
	}
	u := Unit{Name: name, ActiveState: "active"}
	_ = os.RemoveAll(filepath.Join(root, u.controlGroup(s.scope)))
}
