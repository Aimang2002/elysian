package systemd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Aimang2002/elysian/internal/core"
)

// D-Bus names of the systemd manager.
const (
	busName      = "org.freedesktop.systemd1"
	managerPath  = dbus.ObjectPath("/org/freedesktop/systemd1")
	unitPathRoot = dbus.ObjectPath("/org/freedesktop/systemd1/unit")
	ifaceManager = "org.freedesktop.systemd1.Manager"
	ifaceUnit    = "org.freedesktop.systemd1.Unit"
	ifaceService = "org.freedesktop.systemd1.Service"
	ifaceProps   = "org.freedesktop.DBus.Properties"
	// polkit, which systemd asks before it lets a client control a
	// system unit; the provider asks it the same question beforehand.
	polkitName      = "org.freedesktop.PolicyKit1"
	polkitPath      = dbus.ObjectPath("/org/freedesktop/PolicyKit1/Authority")
	ifacePolkitAuth = "org.freedesktop.PolicyKit1.Authority"
)

// The method whitelist (ADR-0015, ADR-0018). Every call goes through
// bus.call, which refuses any member that is not in the bus's set; the
// tests check the fake systemd never sees anything else.
const (
	mGetUnit       = ifaceManager + ".GetUnit"
	mLoadUnit      = ifaceManager + ".LoadUnit"
	mListUnits     = ifaceManager + ".ListUnitsByPatterns"
	mListUnitFiles = ifaceManager + ".ListUnitFilesByPatterns"
	mStartUnit     = ifaceManager + ".StartUnit"
	mStopUnit      = ifaceManager + ".StopUnit"
	mRestartUnit   = ifaceManager + ".RestartUnit"
	mEnable        = ifaceManager + ".EnableUnitFiles"
	mDisable       = ifaceManager + ".DisableUnitFiles"
	mReload        = ifaceManager + ".Reload"
	mSubscribe     = ifaceManager + ".Subscribe"
	mGet           = ifaceProps + ".Get"
	mGetAll        = ifaceProps + ".GetAll"
	// mCheckAuthorization goes to polkit, not to systemd.
	mCheckAuthorization = ifacePolkitAuth + ".CheckAuthorization"
)

// readMethods may be called on either bus; they never change anything.
var readMethods = []string{mGetUnit, mLoadUnit, mListUnits, mGet, mGetAll}

// controlMethods may be called on either bus. On the system bus systemd
// itself decides whether the panel's account may (SPEC-0015).
var controlMethods = []string{mStartUnit, mStopUnit, mRestartUnit, mEnable, mDisable, mReload}

// userMethods may additionally be called on the user bus, and only there.
var userMethods = []string{mListUnitFiles, mSubscribe}

// systemMethods may additionally be called on the system bus, and only
// there: the question to polkit whether a control would be allowed.
var systemMethods = []string{mCheckAuthorization}

// Signals the provider listens to.
const (
	sigJobRemoved        = ifaceManager + ".JobRemoved"
	sigUnitNew           = ifaceManager + ".UnitNew"
	sigUnitRemoved       = ifaceManager + ".UnitRemoved"
	sigPropertiesChanged = ifaceProps + ".PropertiesChanged"
	sigNameOwnerChanged  = "org.freedesktop.DBus.NameOwnerChanged"
)

// Default bus addresses.
const (
	defaultSystemBus = "unix:path=/run/dbus/system_bus_socket"
	// forbidDefaultEnv, when set to 1, makes dialling a default bus panic:
	// the end-to-end tests run the real binary with it so that a test that
	// forgot to point the provider at the fake systemd fails instead of
	// talking to the real one. Test binaries (testing.Testing) always
	// forbid it.
	forbidDefaultEnv = "ELYSIAN_TEST_FORBID_DEFAULT_SYSTEMD"
)

// defaultUserBus is the session bus of the user the manager runs as.
func defaultUserBus() string {
	if a := os.Getenv("DBUS_SESSION_BUS_ADDRESS"); a != "" {
		return a
	}
	return fmt.Sprintf("unix:path=/run/user/%d/bus", os.Getuid())
}

// Causes of systemd_unavailable (reason param "cause").
const (
	causeSocketMissing     = "socket_missing"
	causePermissionDenied  = "permission_denied"
	causeConnectionRefused = "connection_refused"
	causeTimeout           = "timeout"
	causeManagerMissing    = "manager_missing"
	causeDisconnected      = "disconnected"
	causeOther             = "other"
)

// unavailableError: the manager cannot be asked right now.
type unavailableError struct {
	scope  string
	cause  string
	detail string
}

func (e *unavailableError) Error() string {
	return fmt.Sprintf("systemd (%s) unavailable: %s", e.scope, e.detail)
}

// errNoSuchUnit is GetUnit's answer for a unit that is not loaded.
var errNoSuchUnit = errors.New("no such unit")

// jobResult is the end of a systemd job.
type jobResult struct {
	result string
	err    error
}

type doneJob struct {
	result string
	at     time.Time
}

// busOptions configure one bus.
type busOptions struct {
	scope   string
	addr    string
	isDef   bool // addr is the default, not configured
	allowed []string
	timeout time.Duration
	// minRedial is the shortest time between two dial attempts made on
	// behalf of callers (the watcher redials with its own backoff).
	minRedial time.Duration
	log       *slog.Logger
	// subscribe asks the manager for signals after connecting (user bus).
	// Without it systemd still sends JobRemoved for the jobs this
	// connection queued, which is all the system bus needs.
	subscribe bool
	// onLoad is told every unit name LoadUnit was called for.
	onLoad func(name string)
}

// bus owns the connection to one manager: dialling, the signal
// dispatcher, job completion and the change notifications for the
// watcher. It never retries by itself; callers (the watcher) do.
type bus struct {
	o       busOptions
	allowed map[string]bool

	dialMu sync.Mutex // serialises dialling only

	mu       sync.Mutex
	conn     *dbus.Conn
	closed   bool
	lastDial time.Time
	lastErr  error
	gen      int
	jobs     map[dbus.ObjectPath]chan jobResult
	done     map[dbus.ObjectPath]doneJob
	// dirty are unit object paths with changed properties; names are
	// units that appeared or disappeared. The watcher drains both.
	dirty map[dbus.ObjectPath]bool
	names map[string]bool

	// state is signalled when the connection comes or goes, events when
	// dirty or names gain entries. Both never block the sender.
	state  chan struct{}
	events chan struct{}

	wg sync.WaitGroup
}

func newBus(o busOptions) *bus {
	b := &bus{o: o, allowed: map[string]bool{}, jobs: map[dbus.ObjectPath]chan jobResult{}, done: map[dbus.ObjectPath]doneJob{},
		dirty: map[dbus.ObjectPath]bool{}, names: map[string]bool{}, state: make(chan struct{}, 1), events: make(chan struct{}, 1)}
	for _, m := range o.allowed {
		b.allowed[m] = true
	}
	return b
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// connected reports whether a connection is up.
func (b *bus) connected() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.conn != nil
}

// lastError is the reason of the last failed dial or the lost connection.
func (b *bus) lastError() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.lastErr == nil {
		return &unavailableError{scope: b.o.scope, cause: causeDisconnected, detail: "not connected yet"}
	}
	return b.lastErr
}

// get returns the connection, dialling when there is none and no dial
// was attempted within minRedial (force dials regardless).
func (b *bus) get(ctx context.Context, force bool) (*dbus.Conn, error) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, &unavailableError{scope: b.o.scope, cause: causeDisconnected, detail: "provider closed"}
	}
	if b.conn != nil {
		c := b.conn
		b.mu.Unlock()
		return c, nil
	}
	if !force && b.lastErr != nil && time.Since(b.lastDial) < b.o.minRedial {
		err := b.lastErr
		b.mu.Unlock()
		return nil, err
	}
	b.mu.Unlock()

	b.dialMu.Lock()
	defer b.dialMu.Unlock()
	b.mu.Lock()
	if b.conn != nil { // another caller connected meanwhile
		c := b.conn
		b.mu.Unlock()
		return c, nil
	}
	b.mu.Unlock()
	conn, sigs, err := b.dial(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lastDial = time.Now()
	if err != nil {
		b.lastErr = err
		return nil, err
	}
	if b.closed {
		_ = conn.Close()
		return nil, &unavailableError{scope: b.o.scope, cause: causeDisconnected, detail: "provider closed"}
	}
	b.conn, b.lastErr = conn, nil
	b.gen++
	b.wg.Add(1)
	// The routing loop outlives the caller's ctx (it ends with the
	// connection) but runs under the same supervisor (SPEC-0013 A6).
	go b.dispatch(core.WithLoops(context.Background(), core.LoopsFrom(ctx, b.o.log)), conn, sigs)
	signal(b.state)
	return conn, nil
}

// checkAllowed panics in tests that would dial a real bus.
func (b *bus) checkAllowed() {
	if b.o.isDef && (testing.Testing() || os.Getenv(forbidDefaultEnv) == "1") {
		panic("systemd provider: a test dialled the real " + b.o.scope + " bus " + b.o.addr + "; configure providers.systemd.user_bus/system_bus")
	}
}

// parseAddress takes the first unix address of a D-Bus address list.
func parseAddress(addr string) (network, address string, err error) {
	first, _, _ := strings.Cut(addr, ";")
	transport, kvs, ok := strings.Cut(first, ":")
	if !ok || transport != "unix" {
		return "", "", fmt.Errorf("unsupported D-Bus address %q (only unix:path= and unix:abstract=)", addr)
	}
	for _, kv := range strings.Split(kvs, ",") {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "path":
			return "unix", unescapeAddr(v), nil
		case "abstract":
			return "unix", "@" + unescapeAddr(v), nil
		}
	}
	return "", "", fmt.Errorf("unsupported D-Bus address %q (no path= or abstract=)", addr)
}

// unescapeAddr undoes D-Bus address escaping (%xx).
func unescapeAddr(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			var c byte
			if _, err := fmt.Sscanf(s[i+1:i+3], "%02x", &c); err == nil {
				b.WriteByte(c)
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// dial connects, authenticates and subscribes within the call timeout.
func (b *bus) dial(ctx context.Context) (*dbus.Conn, chan *dbus.Signal, error) {
	b.checkAllowed()
	network, address, err := parseAddress(b.o.addr)
	if err != nil {
		return nil, nil, &unavailableError{scope: b.o.scope, cause: causeOther, detail: err.Error()}
	}
	dctx, cancel := context.WithTimeout(ctx, b.o.timeout)
	defer cancel()
	var d net.Dialer
	nc, err := d.DialContext(dctx, network, address)
	if err != nil {
		return nil, nil, b.unavailable(err)
	}
	if dl, ok := dctx.Deadline(); ok {
		_ = nc.SetDeadline(dl)
	}
	conn, err := dbus.NewConn(nc)
	if err != nil {
		_ = nc.Close()
		return nil, nil, b.unavailable(err)
	}
	fail := func(err error) (*dbus.Conn, chan *dbus.Signal, error) {
		_ = conn.Close()
		return nil, nil, b.unavailable(err)
	}
	if err := conn.Auth(nil); err != nil {
		return fail(err)
	}
	if err := conn.Hello(); err != nil {
		return fail(err)
	}
	_ = nc.SetDeadline(time.Time{})
	sigs := make(chan *dbus.Signal, 256)
	conn.Signal(sigs)
	matches := [][]dbus.MatchOption{
		{dbus.WithMatchSender(busName), dbus.WithMatchObjectPath(managerPath), dbus.WithMatchInterface(ifaceManager), dbus.WithMatchMember("JobRemoved")},
		{dbus.WithMatchSender(busName), dbus.WithMatchObjectPath(managerPath), dbus.WithMatchInterface(ifaceManager), dbus.WithMatchMember("UnitNew")},
		{dbus.WithMatchSender(busName), dbus.WithMatchObjectPath(managerPath), dbus.WithMatchInterface(ifaceManager), dbus.WithMatchMember("UnitRemoved")},
		{dbus.WithMatchSender(busName), dbus.WithMatchPathNamespace(unitPathRoot), dbus.WithMatchInterface(ifaceProps), dbus.WithMatchMember("PropertiesChanged")},
		{dbus.WithMatchSender("org.freedesktop.DBus"), dbus.WithMatchInterface("org.freedesktop.DBus"), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, busName)},
	}
	for _, m := range matches {
		if err := conn.AddMatchSignalContext(dctx, m...); err != nil {
			return fail(err)
		}
	}
	if b.o.subscribe {
		if err := b.callOn(dctx, conn, managerPath, mSubscribe).Err; err != nil {
			return fail(err)
		}
	} else if err := b.callOn(dctx, conn, managerPath, mGet, ifaceManager, "Version").Err; err != nil {
		// The system bus gets no Subscribe (not on its whitelist), so it
		// is not flooded with every unit's changes; asking
		// for a property proves the manager is there.
		return fail(err)
	}
	return conn, sigs, nil
}

// unavailable classifies a connection-level failure.
func (b *bus) unavailable(err error) error {
	var ue *unavailableError
	if errors.As(err, &ue) {
		return ue
	}
	cause := causeOther
	var de dbus.Error
	var dep *dbus.Error
	name := ""
	if errors.As(err, &de) {
		name = de.Name
	} else if errors.As(err, &dep) {
		name = dep.Name
	}
	switch {
	case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ENOENT):
		cause = causeSocketMissing
	case errors.Is(err, syscall.EACCES), errors.Is(err, os.ErrPermission), name == "org.freedesktop.DBus.Error.AccessDenied":
		cause = causePermissionDenied
	case errors.Is(err, syscall.ECONNREFUSED):
		cause = causeConnectionRefused
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded):
		cause = causeTimeout
	case name == "org.freedesktop.DBus.Error.ServiceUnknown", name == "org.freedesktop.DBus.Error.NameHasNoOwner":
		cause = causeManagerMissing
	case errors.Is(err, dbus.ErrClosed), errors.Is(err, syscall.EPIPE), errors.Is(err, syscall.ECONNRESET):
		cause = causeDisconnected
	}
	return &unavailableError{scope: b.o.scope, cause: cause, detail: err.Error()}
}

// callOn calls a whitelisted method on conn. A member outside the bus's
// whitelist is refused here, before anything is sent.
func (b *bus) callOn(ctx context.Context, conn *dbus.Conn, path dbus.ObjectPath, method string, args ...any) *dbus.Call {
	if !b.allowed[method] {
		return &dbus.Call{Err: fmt.Errorf("systemd provider: %s is not on the %s bus whitelist", method, b.o.scope)}
	}
	if method == mLoadUnit && b.o.onLoad != nil && len(args) == 1 {
		if name, ok := args[0].(string); ok {
			b.o.onLoad(name)
		}
	}
	dest := busName
	if method == mCheckAuthorization {
		dest = polkitName
	}
	return conn.Object(dest, path).CallWithContext(ctx, method, 0, args...)
}

// polkitSubject is polkit's subject, (sa{sv}).
type polkitSubject struct {
	Kind    string
	Details map[string]dbus.Variant
}

// polkitResult is CheckAuthorization's reply, (bba{ss}).
type polkitResult struct {
	Authorized bool
	Challenge  bool
	Details    map[string]string
}

// checkAuthorization asks polkit whether this connection may do action
// with details, without interaction (flags 0): a question that needs a
// password is a no.
func (b *bus) checkAuthorization(ctx context.Context, action string, details map[string]string) (bool, error) {
	conn, err := b.get(ctx, false)
	if err != nil {
		return false, err
	}
	names := conn.Names()
	if len(names) == 0 {
		return false, errors.New("the connection has no unique bus name")
	}
	if details == nil {
		details = map[string]string{}
	}
	subject := polkitSubject{Kind: "system-bus-name", Details: map[string]dbus.Variant{"name": dbus.MakeVariant(names[0])}}
	c, err := b.call(ctx, polkitPath, mCheckAuthorization, subject, action, details, uint32(0), "")
	if err != nil {
		return false, err
	}
	var r polkitResult
	if err := c.Store(&r); err != nil {
		return false, fmt.Errorf("CheckAuthorization: unexpected reply: %w", err)
	}
	return r.Authorized, nil
}

// call calls a whitelisted method with the call timeout. Connection
// failures come back as *unavailableError.
func (b *bus) call(ctx context.Context, path dbus.ObjectPath, method string, args ...any) (*dbus.Call, error) {
	if !b.allowed[method] {
		return nil, fmt.Errorf("systemd provider: %s is not on the %s bus whitelist", method, b.o.scope)
	}
	conn, err := b.get(ctx, false)
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, b.o.timeout)
	defer cancel()
	c := b.callOn(cctx, conn, path, method, args...)
	if c.Err != nil {
		return nil, b.callError(c.Err)
	}
	return c, nil
}

// callError maps a method error: connection problems are unavailable,
// systemd's own errors stay errors.
func (b *bus) callError(err error) error {
	name := ""
	var de dbus.Error
	var dep *dbus.Error
	if errors.As(err, &de) {
		name = de.Name
	} else if errors.As(err, &dep) {
		name = dep.Name
	}
	switch {
	case name == "org.freedesktop.systemd1.NoSuchUnit":
		return errNoSuchUnit
	case name == "org.freedesktop.DBus.Error.ServiceUnknown", name == "org.freedesktop.DBus.Error.NameHasNoOwner",
		name == "org.freedesktop.DBus.Error.NoReply", name == "org.freedesktop.DBus.Error.Disconnected",
		errors.Is(err, dbus.ErrClosed), errors.Is(err, context.DeadlineExceeded),
		// The bus went away between two calls: writing to the dead
		// socket fails before the connection notices it is closed.
		errors.Is(err, syscall.EPIPE), errors.Is(err, syscall.ECONNRESET):
		return b.unavailable(err)
	case name != "":
		return &systemdError{name: name, msg: err.Error()}
	}
	return err
}

// systemdError is an error systemd returned for a call.
type systemdError struct {
	name string
	msg  string
}

func (e *systemdError) Error() string { return e.name + ": " + e.msg }

// dispatch routes the signals of one connection until it closes, then
// marks the bus down and fails the jobs waiting on it.
func (b *bus) dispatch(ctx context.Context, conn *dbus.Conn, sigs chan *dbus.Signal) {
	defer b.wg.Done()
	core.RunLoop(ctx, "systemd.signals", func(context.Context) { b.route(conn, sigs) })
	b.mu.Lock()
	if b.conn == conn {
		b.conn = nil
		b.lastErr = &unavailableError{scope: b.o.scope, cause: causeDisconnected, detail: "connection to the bus was lost"}
		b.lastDial = time.Now()
	}
	for path, ch := range b.jobs {
		ch <- jobResult{err: b.lastErr}
		delete(b.jobs, path)
	}
	b.mu.Unlock()
	signal(b.state)
}

// route handles the signals of one connection until the channel closes;
// after a recovered panic it is called again and goes on with the next
// signal.
func (b *bus) route(conn *dbus.Conn, sigs chan *dbus.Signal) {
	for s := range sigs {
		switch s.Name {
		case sigJobRemoved:
			var id uint32
			var path dbus.ObjectPath
			var unit, result string
			if err := dbus.Store(s.Body, &id, &path, &unit, &result); err == nil {
				b.jobDone(path, result)
			}
		case sigUnitNew, sigUnitRemoved:
			var name string
			var path dbus.ObjectPath
			if err := dbus.Store(s.Body, &name, &path); err == nil {
				b.mu.Lock()
				b.names[name] = true
				b.mu.Unlock()
				signal(b.events)
			}
		case sigPropertiesChanged:
			b.mu.Lock()
			b.dirty[s.Path] = true
			b.mu.Unlock()
			signal(b.events)
		case sigNameOwnerChanged:
			// The manager went away or came back (a manager restart
			// loses our subscription): start over with a new
			// connection, which subscribes again.
			_ = conn.Close()
		}
	}
}

// jobDone delivers a JobRemoved to its waiter or keeps it for a waiter
// that has not registered yet (the signal can overtake the reply).
func (b *bus) jobDone(path dbus.ObjectPath, result string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ch, ok := b.jobs[path]; ok {
		ch <- jobResult{result: result}
		delete(b.jobs, path)
		return
	}
	now := time.Now()
	for p, d := range b.done {
		if now.Sub(d.at) > 2*time.Minute {
			delete(b.done, p)
		}
	}
	b.done[path] = doneJob{result: result, at: now}
}

// runJob calls a job-creating method and waits for its JobRemoved: the
// job's result decides success (done; skipped means there was nothing
// to do).
func (b *bus) runJob(ctx context.Context, timeout time.Duration, method string, args ...any) error {
	c, err := b.call(ctx, managerPath, method, args...)
	if err != nil {
		return err
	}
	var path dbus.ObjectPath
	if err := c.Store(&path); err != nil {
		return fmt.Errorf("%s: unexpected reply: %w", method, err)
	}
	b.mu.Lock()
	if d, ok := b.done[path]; ok {
		delete(b.done, path)
		b.mu.Unlock()
		return jobError(method, d.result)
	}
	ch := make(chan jobResult, 1)
	b.jobs[path] = ch
	b.mu.Unlock()
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case r := <-ch:
		if r.err != nil {
			return r.err
		}
		return jobError(method, r.result)
	case <-ctx.Done():
		b.forgetJob(path)
		return ctx.Err()
	case <-t.C:
		b.forgetJob(path)
		return &jobFailed{method: method, result: "timeout", waited: timeout}
	}
}

func (b *bus) forgetJob(path dbus.ObjectPath) {
	b.mu.Lock()
	delete(b.jobs, path)
	b.mu.Unlock()
}

// jobFailed is a job that did not end with "done".
type jobFailed struct {
	method string
	result string
	waited time.Duration
}

func (e *jobFailed) Error() string {
	if e.waited > 0 {
		return fmt.Sprintf("%s: the job did not finish within %s", e.method, e.waited)
	}
	return fmt.Sprintf("%s: the job ended with %q", e.method, e.result)
}

func jobError(method, result string) error {
	switch result {
	case "done", "skipped":
		return nil
	}
	return &jobFailed{method: method, result: result}
}

// takeChanges drains the change sets.
func (b *bus) takeChanges() (map[dbus.ObjectPath]bool, map[string]bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	d, n := b.dirty, b.names
	b.dirty, b.names = map[dbus.ObjectPath]bool{}, map[string]bool{}
	return d, n
}

// close closes the connection and waits for its dispatcher; later calls
// fail with unavailable.
func (b *bus) close() {
	b.mu.Lock()
	b.closed = true
	c := b.conn
	b.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
	b.wg.Wait()
}

// dropForTest closes the current connection as if the bus had dropped it.
func (b *bus) dropForTest() {
	b.mu.Lock()
	c := b.conn
	b.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}
