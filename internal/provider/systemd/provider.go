// Package systemd is the systemd Provider (SPEC-0005 A1, ADR-0015): it
// observes, follows and controls existing service units over D-Bus, reads
// their logs with journalctl and their resource usage from cgroup v2.
//
// User units (scope user, the user bus) can be started, stopped, restarted
// and enabled or disabled. System units (scope system, the system bus) can
// be controlled as far as the account the panel runs as may (SPEC-0015,
// ADR-0018): as root everything, otherwise what polkit allows that
// account; the provider asks beforehand and offers only what is allowed,
// and systemd decides in the end. Every D-Bus call goes through a method
// whitelist. The provider never creates, edits or removes unit files, and
// never manages the unit the panel itself runs in.
package systemd

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Aimang2002/elysian/internal/core"
)

// Kind is the provider kind.
const Kind = "systemd"

// Options configures the provider.
type Options struct {
	// UserBus and SystemBus are D-Bus addresses (unix:path=...). Empty
	// means the session bus of the current user and the system bus.
	UserBus   string
	SystemBus string
	// Journalctl is the journalctl executable (default "journalctl" from
	// PATH); tests and the development instance use a fake.
	Journalctl string
	// CgroupRoot is where cgroup v2 is mounted (default /sys/fs/cgroup).
	CgroupRoot string
	// UserUnitDir is where the user's own unit files live; discovery only
	// lists units from there (default ~/.config/systemd/user).
	UserUnitDir string
	// SelfCgroup returns the content of /proc/self/cgroup; the unit found
	// there is the panel's own and can never be managed.
	SelfCgroup func() (string, error)
	// Timeout bounds each D-Bus call (default 10s); JobTimeout bounds
	// waiting for a start/stop/restart job (default 90s).
	Timeout    time.Duration
	JobTimeout time.Duration
	// Reconnect is the first delay before redialling a lost bus; it
	// doubles up to 30s (default 1s).
	Reconnect time.Duration
	// SystemPoll is how often system units are observed: the system bus
	// sends no signals without Subscribe, which is not on its whitelist
	// (default 10s).
	SystemPoll time.Duration
	// Account is the name of the account the panel runs as, shown when
	// the system refuses a control (default: the current user).
	Account string
	// Euid returns the effective user id (default os.Geteuid); root may
	// control every system unit.
	Euid func() int
	// Authorize asks whether the panel may do a polkit action with
	// details (default: polkit's CheckAuthorization on the system bus,
	// without interaction). An error counts as not allowed.
	Authorize func(ctx context.Context, action string, details map[string]string) (bool, error)
	// PermissionTTL is how long an answer of Authorize is kept (default
	// 1m).
	PermissionTTL time.Duration
	// LogsProbe is how long Logs waits for journalctl to fail before it
	// treats the stream as readable (default 500ms).
	LogsProbe time.Duration
	// RecoveryStable is how long a unit must keep running after a restart
	// before it counts as recovered (default 10s, ADR-0013).
	RecoveryStable time.Duration
	// Systemctl and SystemdRun are the binaries of the automatic restore
	// timer (default "systemctl" and "systemd-run" from PATH); the fake
	// systemd replaces them.
	Systemctl  string
	SystemdRun string
	Clock      core.Clock
	Logger     *slog.Logger
}

// tracked is one unit the provider knows about.
type tracked struct {
	ref  unitRef
	path dbus.ObjectPath
}

// Provider is the systemd provider.
type Provider struct {
	opts   Options
	log    *slog.Logger
	user   *userBus
	system *bus
	self   unitRef

	// permMu guards perms, the cached answers of Authorize.
	permMu sync.Mutex
	perms  map[string]permAnswer

	mu    sync.Mutex
	units map[core.UnitID]*tracked
	prev  map[core.UnitID]cpuSample
	// loaded records when LoadUnit was last called per scope/unit: the
	// UnitNew/UnitRemoved signals that systemd sends because of our own
	// loading (and its garbage collection afterwards) are not changes.
	loaded map[string]time.Time
	// discovered are the object paths of the last discovery, so that
	// their state changes refresh the inbox.
	discovered map[dbus.ObjectPath]string
	// changed is signalled per scope when a unit is added (the system
	// watcher connects only while there are system units).
	changed  map[string]chan struct{}
	discover chan struct{}

	// hook is called at named points (tests).
	hook func(point string)
}

// userBus is the user manager: the bus the watcher subscribes on and
// discovery lists unit files from.
type userBus struct{ *bus }

var (
	_ core.Provider          = (*Provider)(nil)
	_ core.Watcher           = (*Provider)(nil)
	_ core.Adopter           = (*Provider)(nil)
	_ core.Forgetter         = (*Provider)(nil)
	_ core.Logger            = (*Provider)(nil)
	_ core.Statser           = (*Provider)(nil)
	_ core.Restarter         = (*Provider)(nil)
	_ core.BootToggler       = (*Provider)(nil)
	_ core.Defaulter         = (*Provider)(nil)
	_ core.DeletePolicy      = (*Provider)(nil)
	_ core.Preflighter       = (*Provider)(nil)
	_ core.CapabilityLimiter = (*Provider)(nil)
	_ core.Discoverer        = (*Provider)(nil)
	_ core.DiscoveryNotifier = (*Provider)(nil)
	_ core.Templater         = (*Provider)(nil)
	_ core.RecoveryChecker   = (*Provider)(nil)
	_ core.RestoreScheduler  = (*Provider)(nil)
)

// suppressWindow: UnitNew/UnitRemoved for a unit we loaded this recently
// are taken as caused by us.
const suppressWindow = 10 * time.Second

// New creates the provider. Nothing is dialled until the first call or
// the watcher runs.
func New(opts Options) *Provider {
	if opts.Journalctl == "" {
		opts.Journalctl = "journalctl"
	}
	if opts.CgroupRoot == "" {
		opts.CgroupRoot = "/sys/fs/cgroup"
	}
	if opts.UserUnitDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			opts.UserUnitDir = filepath.Join(home, ".config", "systemd", "user")
		}
	}
	if opts.SelfCgroup == nil {
		opts.SelfCgroup = readSelfCgroup
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 10 * time.Second
	}
	if opts.JobTimeout <= 0 {
		opts.JobTimeout = 90 * time.Second
	}
	if opts.Reconnect <= 0 {
		opts.Reconnect = time.Second
	}
	if opts.SystemPoll <= 0 {
		opts.SystemPoll = 10 * time.Second
	}
	if opts.LogsProbe <= 0 {
		opts.LogsProbe = 500 * time.Millisecond
	}
	if opts.RecoveryStable <= 0 {
		opts.RecoveryStable = 10 * time.Second
	}
	if opts.Systemctl == "" {
		opts.Systemctl = "systemctl"
	}
	if opts.SystemdRun == "" {
		opts.SystemdRun = "systemd-run"
	}
	if opts.Clock == nil {
		opts.Clock = core.SystemClock{}
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.Account == "" {
		opts.Account = currentAccount()
	}
	if opts.Euid == nil {
		opts.Euid = os.Geteuid
	}
	if opts.PermissionTTL <= 0 {
		opts.PermissionTTL = time.Minute
	}
	p := &Provider{opts: opts, log: opts.Logger.With("provider", Kind), units: map[core.UnitID]*tracked{}, perms: map[string]permAnswer{},
		prev: map[core.UnitID]cpuSample{}, loaded: map[string]time.Time{}, discovered: map[dbus.ObjectPath]string{},
		changed:  map[string]chan struct{}{ScopeUser: make(chan struct{}, 1), ScopeSystem: make(chan struct{}, 1)},
		discover: make(chan struct{}, 1)}
	if content, err := opts.SelfCgroup(); err == nil {
		p.self, _ = parseSelfUnit(content)
	}
	userAddr, userDef := opts.UserBus, false
	if userAddr == "" {
		userAddr, userDef = defaultUserBus(), true
	}
	sysAddr, sysDef := opts.SystemBus, false
	if sysAddr == "" {
		sysAddr, sysDef = defaultSystemBus, true
	}
	if a := os.Getenv("DBUS_SYSTEM_BUS_ADDRESS"); sysDef && a != "" {
		sysAddr = a
	}
	p.user = &userBus{newBus(busOptions{scope: ScopeUser, addr: userAddr, isDef: userDef, allowed: slices.Concat(readMethods, controlMethods, userMethods),
		timeout: opts.Timeout, minRedial: time.Second, log: p.log, subscribe: true, onLoad: p.onLoad(ScopeUser)})}
	p.system = newBus(busOptions{scope: ScopeSystem, addr: sysAddr, isDef: sysDef, allowed: slices.Concat(readMethods, controlMethods, systemMethods),
		timeout: opts.Timeout, minRedial: time.Second, log: p.log, onLoad: p.onLoad(ScopeSystem)})
	if p.opts.Authorize == nil {
		p.opts.Authorize = p.system.checkAuthorization
	}
	return p
}

// Close closes both bus connections (the units keep running). Calls
// after Close report the provider unavailable.
func (p *Provider) Close() {
	p.user.close()
	p.system.close()
}

func (p *Provider) onLoad(scope string) func(string) {
	return func(name string) {
		p.mu.Lock()
		p.loaded[scope+"/"+name] = time.Now()
		p.mu.Unlock()
	}
}

// selfLoaded reports whether a UnitNew/UnitRemoved for name is most likely
// caused by our own LoadUnit.
func (p *Provider) selfLoaded(scope, name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.selfLoadedLocked(scope, name)
}

func (p *Provider) selfLoadedLocked(scope, name string) bool {
	t, ok := p.loaded[scope+"/"+name]
	return ok && time.Since(t) < suppressWindow
}

// Kind implements core.Provider.
func (p *Provider) Kind() string { return Kind }

// Display implements core.Displayer.
func (p *Provider) Display() core.Display {
	return core.Display{Code: "SYSD", Title: "系统服务", Icon: "systemd", Order: 30}
}

// Defaults implements core.Defaulter: systemd has its own Restart=, so the
// reconciler does not repair systemd units by default (overview 7.1).
func (p *Provider) Defaults() core.ProviderDefaults { return core.ProviderDefaults{AutoRepair: false} }

// StopsBeforeDelete implements core.DeletePolicy: deleting a systemd unit
// only removes the panel's configuration; the unit keeps running and its
// unit file is untouched.
func (p *Provider) StopsBeforeDelete() bool { return false }

// DeniedCapabilities implements core.CapabilityLimiter: no exec for any
// unit. What the system does not allow on a system unit depends on the
// moment and is withheld per observation instead (permissions.go).
func (p *Provider) DeniedCapabilities(core.Ref) []core.Capability {
	return []core.Capability{core.CapExec}
}

// Validate implements core.Provider. It checks the format and refuses the
// panel's own unit; it never asks systemd.
func (p *Provider) Validate(raw core.RawSpec) error { return validate(raw, p.self) }

// SelfUnit is the unit the panel runs in (scope, name), empty outside a
// service unit.
func (p *Provider) SelfUnit() (scope, unit string) { return p.self.Scope, p.self.Unit }

func (p *Provider) remember(ref core.Ref) unitRef {
	u := refOf(ref.Spec)
	p.mu.Lock()
	t, had := p.units[ref.ID]
	if !had || t.ref != u {
		p.units[ref.ID] = &tracked{ref: u}
	}
	p.mu.Unlock()
	if !had {
		if ch, ok := p.changed[u.Scope]; ok {
			signal(ch)
		}
	}
	return u
}

func (p *Provider) setPath(id core.UnitID, path dbus.ObjectPath) {
	p.mu.Lock()
	if t, ok := p.units[id]; ok && path != "" {
		t.path = path
	}
	p.mu.Unlock()
}

// snapshot returns the tracked units of one scope.
func (p *Provider) snapshot(scope string) map[core.UnitID]tracked {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[core.UnitID]tracked{}
	for id, t := range p.units {
		if t.ref.Scope == scope {
			out[id] = *t
		}
	}
	return out
}

// Forget implements core.Forgetter.
func (p *Provider) Forget(_ context.Context, id core.UnitID) {
	p.mu.Lock()
	delete(p.units, id)
	delete(p.prev, id)
	p.mu.Unlock()
}

// busFor returns the bus of a scope.
func (p *Provider) busFor(scope string) *bus {
	if scope == ScopeSystem {
		return p.system
	}
	return p.user.bus
}

// Adopt implements core.Adopter: units outlive the manager, adopting is
// observing.
func (p *Provider) Adopt(ctx context.Context, ref core.Ref) (core.Observation, error) {
	return p.Observe(ctx, ref)
}

// Observe implements core.Provider. An unreachable manager or a missing
// unit is an observation (unknown with a reason code), not an error.
func (p *Provider) Observe(ctx context.Context, ref core.Ref) (core.Observation, error) {
	u := p.remember(ref)
	return p.observe(ctx, ref.ID, u), nil
}

func (p *Provider) observe(ctx context.Context, id core.UnitID, u unitRef) core.Observation {
	now := p.opts.Clock.Now()
	path, pr, err := p.busFor(u.Scope).unitProps(ctx, u.Unit)
	p.setPath(id, path)
	if err != nil {
		var ue *unavailableError
		if errors.As(err, &ue) {
			return unavailableObs(id, u, now, err)
		}
		return core.Observation{ID: id, Phase: core.PhaseUnknown, ObservedAt: now, Message: "cannot read unit " + u.Unit + ": " + err.Error()}
	}
	return p.withPermissions(ctx, u, mapProps(id, u, pr, now))
}

// observeLoaded observes a unit only if systemd has it loaded; ok is false
// when it is not (or cannot be asked), and nothing is loaded.
func (p *Provider) observeLoaded(ctx context.Context, id core.UnitID, u unitRef) (core.Observation, bool) {
	b := p.busFor(u.Scope)
	c, err := b.call(ctx, managerPath, mGetUnit, u.Unit)
	if err != nil {
		return core.Observation{}, false
	}
	var path dbus.ObjectPath
	if c.Store(&path) != nil {
		return core.Observation{}, false
	}
	pr, err := b.propsAt(ctx, path)
	if err != nil {
		return core.Observation{}, false
	}
	return p.withPermissions(ctx, u, mapProps(id, u, pr, p.opts.Clock.Now())), true
}

// controlErr turns bus errors into core errors; verb names what was
// tried, for the message when the system refuses.
func (p *Provider) controlErr(u unitRef, verb string, err error) error {
	var ue *unavailableError
	var jf *jobFailed
	var se *systemdError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errNoSuchUnit):
		return core.Errorf(core.CodeNotFound, "unit %s does not exist", u.Unit).WithHint("the unit file was removed or renamed; unregister the unit or restore the unit file")
	case errors.As(err, &ue):
		return core.Errorf(core.CodeProviderUnavailable, "systemd (%s) is unavailable: %s", u.Scope, ue.detail)
	case errors.As(err, &jf):
		if jf.waited > 0 {
			return core.Errorf(core.CodeTimeout, "%s: %s", u.Unit, jf.Error())
		}
		return core.Errorf(core.CodeConflict, "%s: %s", u.Unit, jf.Error()).WithHint("see the unit's logs for why the job failed")
	case errors.As(err, &se):
		if se.name == "org.freedesktop.systemd1.NoSuchUnit" || se.name == "org.freedesktop.systemd1.LoadFailed" {
			return core.Errorf(core.CodeNotFound, "unit %s does not exist", u.Unit)
		}
		if se.name == "org.freedesktop.DBus.Error.AccessDenied" || se.name == "org.freedesktop.DBus.Error.InteractiveAuthorizationRequired" {
			return core.Errorf(core.CodeForbidden, "the panel runs as %s and the system does not allow it to %s %s (%s)", p.opts.Account, verb, u.Unit, se.msg).
				WithHint("run the panel as root, or allow the account " + p.opts.Account + " to manage this unit with a polkit rule (see the deployment guide)")
		}
		return core.Errorf(core.CodeConflict, "systemd: %s", se.msg)
	}
	return err
}

// verbs name the job methods in messages.
var verbs = map[string]string{mStartUnit: "start", mStopUnit: "stop", mRestartUnit: "restart"}

// job runs a start, stop or restart on the unit's own bus. Whether a
// system unit may be controlled is the system's decision: a refusal is
// forbidden. The panel's own unit never gets here (Validate refuses it).
func (p *Provider) job(ctx context.Context, ref core.Ref, method string) error {
	u := p.remember(ref)
	err := p.busFor(u.Scope).runJob(ctx, p.opts.JobTimeout, method, u.Unit, "replace")
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return p.controlErr(u, verbs[method], err)
}

// Start implements core.Provider: StartUnit(name, "replace"), waiting for
// the job. Starting an active unit is a job that ends "done" at once.
func (p *Provider) Start(ctx context.Context, ref core.Ref, _ core.StartOptions) error {
	return p.job(ctx, ref, mStartUnit)
}

// Stop implements core.Provider: StopUnit(name, "replace"). systemd's own
// TimeoutStopSec applies; StopOptions.Timeout cannot change it.
func (p *Provider) Stop(ctx context.Context, ref core.Ref, _ core.StopOptions) error {
	return p.job(ctx, ref, mStopUnit)
}

// Restart implements core.Restarter: RestartUnit(name, "replace").
func (p *Provider) Restart(ctx context.Context, ref core.Ref) error {
	return p.job(ctx, ref, mRestartUnit)
}

// unitFileChange is one entry of Enable/DisableUnitFiles' reply, a(sss).
type unitFileChange struct {
	Type        string
	Filename    string
	Destination string
}

// SetBoot implements core.BootToggler: the unit file state is the boot
// setting. On enables a unit that is not enabled yet, off disables an
// enabled one, each followed by Reload. A unit without an [Install]
// section (static) cannot be toggled.
func (p *Provider) SetBoot(ctx context.Context, ref core.Ref, on bool) error {
	u := p.remember(ref)
	b := p.busFor(u.Scope)
	verb := "disable"
	if on {
		verb = "enable"
	}
	path, pr, err := b.unitProps(ctx, u.Unit)
	if err != nil {
		return p.controlErr(u, verb, err)
	}
	p.setPath(ref.ID, path)
	if pr.LoadState == "not-found" {
		return p.controlErr(u, verb, errNoSuchUnit)
	}
	if bootEnabled(pr.UnitFileState) == on {
		return nil
	}
	if on {
		c, err := b.call(ctx, managerPath, mEnable, []string{u.Unit}, false, false)
		if err != nil {
			return p.controlErr(u, verb, err)
		}
		var carries bool
		var changes []unitFileChange
		if err := c.Store(&carries, &changes); err != nil {
			return p.controlErr(u, verb, err)
		}
		if !carries && len(changes) == 0 {
			return core.Errorf(core.CodeUnsupported, "unit %s has no [Install] section (%s); it cannot be enabled", u.Unit, pr.UnitFileState)
		}
	} else if _, err := b.call(ctx, managerPath, mDisable, []string{u.Unit}, false); err != nil {
		return p.controlErr(u, verb, err)
	}
	_, err = b.call(ctx, managerPath, mReload)
	return p.controlErr(u, "reload the unit files for", err)
}

// Preflight implements core.Preflighter: a unit systemd does not know
// (or an unreachable manager) is a warning. The job engine calls it only
// for principals allowed to make the change.
func (p *Provider) Preflight(ctx context.Context, raw core.RawSpec) []core.PreflightIssue {
	u := refOf(raw)
	if validate(raw, p.self) != nil {
		return nil
	}
	_, pr, err := p.busFor(u.Scope).unitProps(ctx, u.Unit)
	var ue *unavailableError
	switch {
	case errors.As(err, &ue):
		return []core.PreflightIssue{{Code: core.ReasonSystemdUnavailable, Field: "spec.systemd.unit", Message: "systemd is unavailable",
			Params: map[string]string{"scope": u.Scope, "cause": ue.cause, "detail": ue.detail}}}
	case err == nil && pr.LoadState == "not-found":
		return []core.PreflightIssue{{Code: core.ReasonUnitNotFound, Field: "spec.systemd.unit", Message: "unit does not exist",
			Params: map[string]string{"scope": u.Scope, "unit": u.Unit}}}
	}
	return nil
}

// DiscoveryChanges implements core.DiscoveryNotifier.
func (p *Provider) DiscoveryChanges() <-chan struct{} { return p.discover }

func (p *Provider) at(point string) {
	if p.hook != nil {
		p.hook(point)
	}
}
