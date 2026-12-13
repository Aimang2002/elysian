// Package app is the composition root: it creates every registry, store,
// the event bus, the unit table, the job engine, the reconciler, the health
// scheduler and the boot tracker, and runs them. It is the only place that
// knows concrete implementations; adding one means registering it here.
//
// WP2 attaches the HTTP API on top: build the server from an *App after
// New, start serving once Ready is closed, and submit every change through
// App.Jobs (never call providers directly).
package app

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Aimang2002/elysian/internal/alert"
	"github.com/Aimang2002/elysian/internal/api"
	"github.com/Aimang2002/elysian/internal/auth"
	"github.com/Aimang2002/elysian/internal/boot"
	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/discovery"
	"github.com/Aimang2002/elysian/internal/diskguard"
	"github.com/Aimang2002/elysian/internal/events"
	"github.com/Aimang2002/elysian/internal/host"
	"github.com/Aimang2002/elysian/internal/jobs"
	"github.com/Aimang2002/elysian/internal/logs"
	"github.com/Aimang2002/elysian/internal/notify"
	"github.com/Aimang2002/elysian/internal/policy"
	"github.com/Aimang2002/elysian/internal/probe"
	"github.com/Aimang2002/elysian/internal/procfs"
	"github.com/Aimang2002/elysian/internal/provider/docker"
	"github.com/Aimang2002/elysian/internal/provider/process"
	"github.com/Aimang2002/elysian/internal/provider/process/runner"
	"github.com/Aimang2002/elysian/internal/provider/process/runner/native"
	"github.com/Aimang2002/elysian/internal/provider/process/runtime"
	"github.com/Aimang2002/elysian/internal/provider/systemd"
	"github.com/Aimang2002/elysian/internal/reconcile"
	"github.com/Aimang2002/elysian/internal/redact"
	"github.com/Aimang2002/elysian/internal/registry"
	"github.com/Aimang2002/elysian/internal/stats"
	"github.com/Aimang2002/elysian/internal/store/groupfs"
	"github.com/Aimang2002/elysian/internal/store/specfs"
	"github.com/Aimang2002/elysian/internal/store/sqlite"
	"github.com/Aimang2002/elysian/internal/tlscert"
	"github.com/Aimang2002/elysian/internal/version"
	"github.com/Aimang2002/elysian/internal/webui"
)

// Options carries injectable dependencies (tests override them).
type Options struct {
	Logger *slog.Logger
	Clock  core.Clock
	// BootID and BootTime identify the current boot (default: /proc).
	BootID   func() (string, error)
	BootTime func() (time.Time, error)
	// RepairBackoff is the minimum time between automatic repairs of one
	// unit (tests shorten it).
	RepairBackoff time.Duration
	// LogPoll is the polling interval of following log streams.
	LogPoll time.Duration
	// DisableHTTP skips the HTTP listener (tests use Handler directly).
	DisableHTTP bool
	// PasswordParams overrides the argon2id cost (tests use cheap ones).
	PasswordParams auth.Params
	// LoginLockout overrides how long a source is locked after too many
	// failed logins (default 5m; tests shorten it).
	LoginLockout time.Duration
	// DevMode enables development-only endpoints (POST /dev/simulate-boot).
	// Only `elysian serve --dev` sets it; there is no config key for it.
	DevMode bool
	// Alert overrides the alerting manager's timing and dependencies
	// (tests); Home, stores, bus, clock, units and boot facts are filled in.
	Alert alert.Options
	// Loops supervises the background loops (SPEC-0013 A6); tests set
	// its backoff and fault injection. Default: logs to Logger, backoff
	// 1s to 1m.
	Loops *core.Loops
	// ACME adjusts the ACME certificate's options when tls.acme is set
	// (tests: the fake CA's client, short retries).
	ACME func(*tlscert.ACMEOptions)
}

// App is the assembled manager. Fields are ready after New; background
// loops run inside Run.
type App struct {
	Config config.Config
	Clock  core.Clock
	Log    *slog.Logger

	Bus   *events.Bus
	State *sqlite.Store
	Specs *specfs.Store
	// Groups stores group definitions (groups.d).
	Groups *groupfs.Store

	// Extension registries (overview section 16).
	Providers       *core.Registry[core.Provider]
	Probes          *core.Registry[core.ProbeFactory]
	LogSources      *core.Registry[core.LogSource]
	Policies        *core.Registry[core.Policy]
	AuthProviders   *core.Registry[core.AuthProvider]
	Notifiers       *core.Registry[core.NotifierFactory]
	AlertEvaluators *core.Registry[core.AlertEvaluator]
	Responders      *core.Registry[core.Responder]
	Runners         *runner.Registry
	Runtimes        *runtime.Registry

	// Policy is the active policy, consulted before every job.
	Policy core.Policy
	// Usage counts budgets and cooldowns; Automation is the global
	// automation switch (SPEC-0007 3.1).
	Usage      *policy.Ledger
	Automation *policy.Switch
	// AccessPathLevel is policy.access_path (ADR-0013), fixed until the
	// panel is reloaded or restarted.
	AccessPathLevel core.AccessPathLevel

	Units      *registry.Units
	Discovery  *discovery.Service
	Jobs       *jobs.Engine
	Health     *probe.Scheduler
	Reconciler *reconcile.Reconciler
	Boot       *boot.Tracker
	Auth       *auth.Service
	Stats      *stats.Sampler
	// Host samples the machine itself (SPEC-0008).
	Host *host.Service
	// Storage watches the data directory's disk (SPEC-0013 A5).
	Storage *diskguard.Guard
	Alerts  *alert.Manager
	API     *api.Server
	// BootSession is the current boot; NewBoot reports whether this
	// manager start is the first one of the boot.
	BootSession core.BootSession
	NewBoot     bool

	opts  Options
	loops *core.Loops
	// tls is the certificate of the panel's own HTTPS (nil: plain HTTP);
	// acme is set when it comes from an ACME CA (SPEC-0013 C1).
	tls      tlscert.Source
	acme     *tlscert.ACME
	recorder *events.Recorder
	process  *process.Provider
	systemd  *systemd.Provider
	lock     *os.File
	ready    chan struct{}
}

// New assembles the manager for cfg. It takes the ELYSIAN_HOME lock, opens the
// stores, detects the boot session (resetting intents on a new boot) and
// loads persisted intents. It does not start any background work.
func New(ctx context.Context, cfg config.Config, opts Options) (_ *App, err error) {
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.Clock == nil {
		opts.Clock = core.SystemClock{}
	}
	if opts.BootID == nil {
		opts.BootID = procfs.BootID
	}
	if opts.BootTime == nil {
		opts.BootTime = func() (time.Time, error) {
			s, err := procfs.BootTime()
			return time.Unix(s, 0), err
		}
	}
	if opts.Loops == nil {
		opts.Loops = &core.Loops{}
	}
	if opts.Loops.Logger == nil {
		opts.Loops.Logger = opts.Logger
	}
	a := &App{Config: cfg, Clock: opts.Clock, Log: opts.Logger, ready: make(chan struct{}), opts: opts, loops: opts.Loops}
	defer func() {
		if err != nil {
			a.closeStores()
		}
	}()
	for _, d := range []string{cfg.Home, cfg.UnitsDir(), cfg.RunDir(), cfg.LogsDir(), filepath.Dir(cfg.DatabasePath())} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, fmt.Errorf("create %s: %w", d, err)
		}
	}
	if err := a.takeLock(); err != nil {
		return nil, err
	}

	// Before the database is opened: opening it would quietly fix the
	// mode of ops.db itself, and the change is to be logged (SPEC-0013 B7).
	tightenRuntime(cfg, opts.Logger)
	if a.tls, a.acme, err = newTLS(cfg, opts); err != nil {
		return nil, err
	}
	a.State, err = sqlite.Open(ctx, cfg.DatabasePath(), opts.Clock)
	if err != nil {
		return nil, err
	}
	lastID, err := a.State.LastEventID(ctx)
	if err != nil {
		return nil, err
	}
	a.Bus = events.NewBus(opts.Clock, lastID, opts.Logger)
	a.recorder = events.NewRecorder(a.Bus, a.State, opts.Logger)

	// Extension registries.
	a.LogSources = core.NewRegistry[core.LogSource]("log source")
	fileLogs := logs.NewFileSource(opts.Clock, opts.LogPoll)
	_ = a.LogSources.Register(fileLogs.Kind(), fileLogs)
	a.Runners = runner.NewRegistry()
	_ = a.Runners.Register(native.Name, native.New(opts.Clock, native.WithBootID(opts.BootID)))
	a.Runtimes = runtime.NewRegistry()
	a.Providers = core.NewRegistry[core.Provider]("provider")
	if cfg.ProviderEnabled(process.Kind) {
		a.process, err = process.New(process.Options{
			RunDir: cfg.RunDir(), LogsDir: cfg.LogsDir(), Clock: opts.Clock, Logger: opts.Logger,
			Runners: a.Runners, Runtimes: a.Runtimes, LogSource: fileLogs,
			RotateCheck: cfg.Logs.RotateCheck.D(), BootID: opts.BootID, Loops: a.loops,
		})
		if err != nil {
			return nil, err
		}
		_ = a.Providers.Register(process.Kind, a.process)
	}
	if cfg.ProviderEnabled(docker.Kind) {
		dc := cfg.Provider(docker.Kind)
		_ = a.Providers.Register(docker.Kind, docker.New(docker.Options{
			Socket: dc.Socket, Timeout: dc.Timeout.D(), Clock: opts.Clock, Logger: opts.Logger,
		}))
	}
	if cfg.ProviderEnabled(systemd.Kind) {
		sc := cfg.Provider(systemd.Kind)
		a.systemd = systemd.New(systemd.Options{
			UserBus: sc.UserBus, SystemBus: sc.SystemBus, Journalctl: sc.Journalctl, CgroupRoot: sc.CgroupRoot,
			Systemctl: sc.Systemctl, SystemdRun: sc.SystemdRun, RecoveryStable: sc.RecoveryStable.D(),
			Timeout: sc.Timeout.D(), Clock: opts.Clock, Logger: opts.Logger,
		})
		_ = a.Providers.Register(systemd.Kind, a.systemd)
	}
	a.Probes = probe.NewRegistry(opts.Clock)
	level, err := cfg.Policy.AccessPathLevel()
	if err != nil {
		return nil, err
	}
	a.AccessPathLevel = level
	if a.Usage, err = policy.NewLedger(ctx, a.State, opts.Clock); err != nil {
		return nil, err
	}
	if a.Automation, err = policy.NewSwitch(ctx, a.State, opts.Clock); err != nil {
		return nil, err
	}
	a.Policies = policy.NewRegistry(policy.Builtin{AccessPath: policy.AccessPath(level), Clock: opts.Clock,
		Usage: a.Usage, Automation: a.Automation})
	a.Policy, _ = a.Policies.Get(policy.BuiltinName)
	a.Auth, err = auth.New(auth.Options{Store: a.State, Clock: opts.Clock, Logger: opts.Logger,
		SessionTTL: cfg.Auth.SessionTTL.D(), Params: opts.PasswordParams, LockoutDuration: opts.LoginLockout,
		Login: auth.LoginLimits{Rate: cfg.HTTP.Limits.LoginRate, Burst: cfg.HTTP.Limits.LoginBurst,
			GlobalRate: cfg.HTTP.Limits.LoginGlobalRate, Concurrency: cfg.HTTP.Limits.LoginConcurrency}})
	if err != nil {
		return nil, err
	}
	a.AuthProviders = auth.NewRegistry(a.Auth)
	if err := a.migrateTokens(ctx); err != nil {
		return nil, err
	}
	if err := a.migrateHostRead(ctx); err != nil {
		return nil, err
	}
	// Notification channels and alert rules (M4); responders arrive with
	// automatic remediation (M5).
	a.Notifiers = notify.NewRegistry(nil)
	a.AlertEvaluators = core.NewRegistry[core.AlertEvaluator]("alert evaluator")
	a.Responders = core.NewRegistry[core.Responder]("responder")
	for _, r := range alert.BuiltinResponders() {
		_ = a.Responders.Register(r.Kind(), r)
	}

	a.Groups, err = groupfs.Open(cfg.GroupsDir())
	if err != nil {
		return nil, err
	}
	a.Specs, err = specfs.Open(specfs.Options{
		Dir: cfg.UnitsDir(), Validator: registry.NewValidator(cfg.Node, a.Providers, a.Probes),
		Clock: opts.Clock, Logger: opts.Logger,
	})
	if err != nil {
		return nil, err
	}

	a.Boot = boot.New(boot.Options{
		Store: a.State, Intents: a.State, Bus: a.Bus, Clock: opts.Clock, Logger: opts.Logger,
		SettleTimeout: cfg.Boot.SettleTimeout.D(), StablePeriod: cfg.Boot.StablePeriod.D(), BootID: opts.BootID, BootTime: opts.BootTime,
	})
	a.BootSession, a.NewBoot, err = a.Boot.Detect(ctx)
	if err != nil {
		return nil, err
	}
	// On a new boot every unit starts from its spec (Detect cleared the
	// stored intents; if that write failed, they are ignored here).
	intents := map[core.UnitID]core.Intent{}
	if !a.NewBoot {
		if intents, err = a.State.LoadIntents(ctx); err != nil {
			return nil, err
		}
	}
	a.Units = registry.NewUnits(registry.Options{
		Node: cfg.Node, Providers: a.Providers, Bus: a.Bus, Intents: a.State, Clock: opts.Clock, Logger: opts.Logger,
		FlapRestarts: cfg.Flapping.Restarts, FlapWindow: cfg.Flapping.Window.D(),
	}, intents)
	a.Health = probe.NewScheduler(a.Probes, a.Units, a.Units.InstanceState, opts.Clock, opts.Logger)
	a.Health.Supervise(a.loops)
	a.Jobs = jobs.New(jobs.Options{
		Units: a.Units, Providers: a.Providers, Policy: a.Policy, Store: a.State, Specs: a.Specs, Bus: a.Bus, Clock: opts.Clock,
		Logger: opts.Logger, StepTimeout: cfg.Jobs.StepTimeout.D(), IdempotencyTTL: cfg.Jobs.IdempotencyTTL.D(),
		HealthyWaitTimeout: cfg.Jobs.HealthyWaitTimeout.D(), AccessRecovery: cfg.Policy.AccessPathRecoveryTimeout.D(),
		Approvals: a.State, ApprovalExpiry: cfg.Approvals.Expiry.D(), NightApprovalExpiry: cfg.Approvals.NightExpiry.D(),
		Quiet: func(t time.Time) (time.Time, bool) {
			if a.Alerts == nil {
				return time.Time{}, false
			}
			return a.Alerts.QuietUntil(t)
		},
		Paused: a.Automation.Paused, Principals: a.Auth,
	})
	intervals := map[string]time.Duration{}
	for kind, pc := range cfg.Providers {
		intervals[kind] = pc.DiscoverInterval.D()
	}
	a.Discovery = discovery.New(discovery.Options{Providers: a.Providers, Units: a.Units, Specs: a.Specs, Store: a.State,
		Bus: a.Bus, Clock: opts.Clock, Logger: opts.Logger, Intervals: intervals})
	_ = a.Jobs.RegisterObjectExecutor(core.ActionAdopt, a.Discovery.ExecAdopt)
	_ = a.Jobs.RegisterObjectExecutor(core.ActionIgnore, a.Discovery.ExecIgnore)
	_ = a.Jobs.RegisterObjectExecutor(core.ActionUnignore, a.Discovery.ExecUnignore)
	statfs := diskguard.Statfs(nil)
	if cfg.Host.StatfsFile != "" {
		statfs = diskguard.FixtureStatfs(cfg.Host.StatfsFile)
	}
	a.Storage = diskguard.New(diskguard.Options{Path: filepath.Dir(cfg.DatabasePath()), Statfs: statfs, Clock: opts.Clock,
		Logger: opts.Logger.With("component", "diskguard")})
	a.Stats = stats.New(stats.Options{Units: a.Units, Providers: a.Providers, Clock: opts.Clock, Logger: opts.Logger,
		Interval: cfg.Stats.Interval.D(), Keep: cfg.Stats.Keep,
		Store: a.State, Retention: cfg.Retention.Metrics.D(), Storage: a.Storage})
	a.Host = a.newHost()
	a.Alerts = a.newAlerts()
	for _, e := range a.Alerts.Evaluators() {
		_ = a.AlertEvaluators.Register(e.Kind(), e)
	}
	redactor, err := redact.New(cfg.Redact.Patterns, notify.FileSecrets{Path: cfg.SecretsPath()}.Values)
	if err != nil {
		return nil, err
	}
	a.API, err = api.New(api.Deps{
		Config: cfg, Clock: opts.Clock, Logger: opts.Logger, Version: version.Version,
		Units: a.Units, Jobs: a.Jobs, Specs: a.Specs, Groups: a.Groups, State: a.State, Bus: a.Bus, Providers: a.Providers, Probes: a.Probes,
		Policy: a.Policy, Auth: a.Auth, Stats: a.Stats, Discovery: a.Discovery, Ready: a.ready, Static: webui.Handler(),
		AccessPathLevel: a.AccessPathLevel,
		Boot:            a.Boot, DevMode: opts.DevMode, Alerts: a.Alerts, Automation: a.Automation, Redactor: redactor,
		Host: a.Host, Storage: a.Storage,
	})
	if err != nil {
		return nil, err
	}
	a.Reconciler = reconcile.New(reconcile.Options{
		Node: cfg.Node, Units: a.Units, Specs: a.Specs, Providers: a.Providers, Health: a.Health, Jobs: a.Jobs,
		Bus: a.Bus, Clock: opts.Clock, Logger: opts.Logger, Interval: cfg.Reconcile.Interval.D(),
		RepairBackoff: opts.RepairBackoff,
	})
	return a, nil
}

// managerStateFile records whether the manager is running ("running") or
// exited cleanly ("stopped"); "running" found at start-up means the
// previous run ended without a clean shutdown (crash, kill -9, power loss).
func (a *App) managerStateFile() string { return filepath.Join(a.Config.RunDir(), "manager.state") }

// newHost assembles the host resource sampler (SPEC-0008).
func (a *App) newHost() *host.Service {
	hc := a.Config.Host
	attr := &host.Attributor{ProcRoot: hc.ProcRoot, Units: a.Units.List, Providers: a.Providers}
	return host.New(host.Options{
		ProcRoot: hc.ProcRoot, SysRoot: hc.SysRoot, NvidiaSMI: hc.NvidiaSMI, NetExclude: hc.NetExclude, StatfsFile: hc.StatfsFile,
		Interval: hc.Interval.D(), Retention: a.Config.Retention.Metrics.D(),
		Store: a.State, Bus: a.Bus, Clock: a.Clock, Logger: a.Log, Attribute: attr.Attribute, Storage: a.Storage,
		Units: func() []host.UnitUsage {
			latest := a.Stats.Latest(3 * a.Stats.Interval())
			out := make([]host.UnitUsage, 0, len(latest))
			for id, st := range latest {
				out = append(out, host.UnitUsage{Unit: id.String(), CPUPercent: st.CPUPercent, RSSBytes: st.RSSBytes})
			}
			return out
		},
	})
}

// newAlerts assembles the alerting manager (SPEC-0006).
func (a *App) newAlerts() *alert.Manager {
	o := a.opts.Alert
	prev, _ := os.ReadFile(a.managerStateFile())
	if o.FlapHold == 0 {
		o.FlapHold = a.Config.Flapping.Window.D()
	}
	o.Home, o.Store, o.Boots, o.Bus, o.Clock, o.Logger, o.Units = a.Config.Home, a.State, a.State, a.Bus, a.Clock, a.Log, a.Units
	if o.Approvals == nil {
		o.Approvals = a.State
	}
	if o.Jobs == nil {
		o.Jobs = a.Jobs
	}
	if o.Responders == nil {
		o.Responders = a.Responders
	}
	if o.Notifiers == nil {
		o.Notifiers = a.Notifiers
	}
	if o.Secrets == nil {
		o.Secrets = notify.FileSecrets{Path: a.Config.SecretsPath()}
	}
	if o.Disk == nil {
		o.Disk = a.Stats
	}
	if o.Host == nil {
		o.Host = a.Host
	}
	if o.Storage == nil {
		o.Storage = a.Storage
	}
	if o.Providers == nil {
		o.Providers = func() map[string]string {
			out := map[string]string{}
			for _, p := range a.Discovery.Snapshot("", false).Providers {
				if !p.Available && p.ReasonCode != "not_asked_yet" {
					why := p.ReasonParams["detail"]
					if why == "" {
						why = p.ReasonCode
					}
					out[p.Provider] = why
				}
			}
			return out
		}
	}
	o.BootID, o.NewBoot, o.BootSettled = a.BootSession.ID, a.NewBoot, !a.BootSession.SettledAt.IsZero()
	o.UncleanShutdown = strings.HasPrefix(string(prev), "running")
	return alert.New(o)
}

func (a *App) writeManagerState(state string) {
	if err := os.WriteFile(a.managerStateFile(), []byte(fmt.Sprintf("%s %d\n", state, os.Getpid())), 0o600); err != nil {
		a.Log.Warn("write manager state", "err", err)
	}
}

// migrateTokens converts pre-M3 tokens (scopes read, operate, admin) into
// the statements of their templates (ADR-0014; admin loses the forbidden
// zone) and records each conversion in the audit.
func (a *App) migrateTokens(ctx context.Context) error {
	done, err := a.Auth.MigrateTokens(ctx)
	if err != nil {
		return fmt.Errorf("migrate tokens: %w", err)
	}
	for _, t := range done {
		a.Log.Info("token migrated to fine-grained permissions", "token", t.ID, "name", t.Name, "template", t.Template)
		entry := core.AuditEntry{Time: a.Clock.Now(), Principal: core.SystemPrincipal("migration"), Action: "tokens.migrate",
			Decision: core.EffectAllow, Result: "migrated",
			Details: map[string]any{"token_id": t.ID, "token_name": t.Name, "scopes": t.Scopes, "template": t.Template, "permissions_version": core.PermissionsVersion}}
		if err := a.State.AppendAudit(ctx, entry); err != nil {
			// SPEC-0013 A5: a failed write never stops the panel.
			a.Log.Error("audit token migration", "token", t.ID, "err", err)
		}
	}
	return nil
}

// migrateHostRead appends host:read to the stored grants of tokens and
// agents made from a template that now holds it (SPEC-0008), and records
// each change in the audit.
func (a *App) migrateHostRead(ctx context.Context) error {
	done, err := a.Auth.MigrateHostRead(ctx)
	if err != nil {
		return fmt.Errorf("migrate grants to host:read: %w", err)
	}
	for _, g := range done {
		a.Log.Info("grant widened with a new permission", "kind", g.Kind, "id", g.ID, "name", g.Name, "template", g.Template, "permission", g.Permission)
		entry := core.AuditEntry{Time: a.Clock.Now(), Principal: core.SystemPrincipal("migration"), Action: "grants.migrate",
			Decision: core.EffectAllow, Result: "migrated",
			Details: map[string]any{"kind": string(g.Kind), "id": g.ID, "name": g.Name, "template": g.Template,
				"added": string(g.Permission), "permissions_version": core.PermissionsVersion}}
		if err := a.State.AppendAudit(ctx, entry); err != nil {
			a.Log.Error("audit grant migration", "id", g.ID, "err", err)
		}
	}
	return nil
}

// takeLock makes sure only one manager runs per ELYSIAN_HOME. The lock file is
// opened close-on-exec, so supervised processes never inherit it.
func (a *App) takeLock() error {
	f, err := os.OpenFile(filepath.Join(a.Config.RunDir(), "manager.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("open manager lock: %w", err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return core.Errorf(core.CodeConflict, "another manager is already running with ELYSIAN_HOME=%s", a.Config.Home)
		}
		return fmt.Errorf("lock manager: %w", err)
	}
	_ = f.Truncate(0)
	_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
	a.lock = f
	return nil
}

// Ready is closed once the unit table reflects the specs and every unit
// has been adopted; serve the API only after that.
func (a *App) Ready() <-chan struct{} { return a.ready }

// Run starts all background work and blocks until ctx is done, then shuts
// down. Shutting down never stops supervised services (ADR-0006).
func (a *App) Run(ctx context.Context) error {
	defer a.closeStores()
	// Every background loop runs supervised (SPEC-0013 A6): a panic is
	// logged and the loop runs again after a pause; the panel goes on.
	ctx = core.WithLoops(ctx, a.loops)
	var wg sync.WaitGroup
	recCtx, stopRecorder := context.WithCancel(core.WithLoops(context.Background(), a.loops))
	recDone := make(chan struct{})
	go func() { core.RunLoop(recCtx, "events.recorder", a.recorder.Run); close(recDone) }()

	if err := a.Jobs.Recover(ctx); err != nil {
		stopRecorder()
		<-recDone
		return err
	}
	if err := a.Reconciler.Init(ctx); err != nil {
		stopRecorder()
		<-recDone
		return err
	}
	// The boot.start job takes the enabled units before the reconciler
	// starts repairing, so a boot starts them once, in dependency order.
	a.Boot.Begin(ctx, &a.BootSession, a.Units, a.Jobs)
	close(a.ready)
	a.Log.Info("manager ready", "home", a.Config.Home, "units", len(a.Units.List()), "boot", a.BootSession.ID, "new_boot", a.NewBoot, "dev_mode", a.opts.DevMode)

	if !a.opts.DisableHTTP {
		if err := a.listen(ctx, &wg); err != nil {
			a.Jobs.Close(time.Second)
			a.Health.Close()
			stopRecorder()
			<-recDone
			return fmt.Errorf("listen on %s: %w", a.Config.Listen, err)
		}
	}
	a.writeManagerState("running")
	withErr := func(what string, run func(context.Context) error) func(context.Context) {
		return func(ctx context.Context) {
			if err := run(ctx); err != nil {
				a.Log.Error(what+" stopped", "err", err)
			}
		}
	}
	core.GoLoop(ctx, &wg, "storage.guard", a.Storage.Run)
	core.GoLoop(ctx, &wg, "stats.sampler", a.Stats.Run)
	core.GoLoop(ctx, &wg, "api.admission_log", a.API.RunAdmissionLog)
	core.GoLoop(ctx, &wg, "retention", a.runRetention)
	core.GoLoop(ctx, &wg, "api.login_summaries", a.API.RunLoginSummaries)
	core.GoLoop(ctx, &wg, "host.sampler", a.Host.Run)
	core.GoLoop(ctx, &wg, "jobs.approvals", a.Jobs.RunApprovals)
	core.GoLoop(ctx, &wg, "alerts", a.Alerts.Run)
	core.GoLoop(ctx, &wg, "discovery", withErr("discovery", a.Discovery.Run))
	core.GoLoop(ctx, &wg, "specs.watcher", withErr("spec watcher", a.Specs.Run))
	core.GoLoop(ctx, &wg, "reconciler", withErr("reconciler", a.Reconciler.Run))
	core.GoLoop(ctx, &wg, "boot", func(ctx context.Context) { a.Boot.Serve(ctx, a.BootSession, a.Units, a.Jobs) })
	if a.acme != nil && !a.opts.DisableHTTP {
		// After listen: the CA's validation connects to the listener.
		core.GoLoop(ctx, &wg, "tls.acme", a.acme.Run)
	}

	<-ctx.Done()
	a.Log.Info("manager shutting down; supervised services keep running")
	a.Jobs.Close(10 * time.Second)
	a.Health.Close()
	wg.Wait()
	if a.process != nil {
		a.process.Close()
	}
	if a.systemd != nil {
		a.systemd.Close()
	}
	stopRecorder()
	<-recDone
	a.writeManagerState("stopped")
	return nil
}

// listen starts the HTTP server on Config.Listen and records the actual
// address in run/http.addr for local CLI clients. The server stops when ctx
// is done; streaming handlers end through the cancelled base context.
func (a *App) listen(ctx context.Context, wg *sync.WaitGroup) error {
	ln, err := net.Listen("tcp", a.Config.Listen)
	if err != nil {
		return err
	}
	scheme := "http"
	if a.tls != nil {
		// The panel's own HTTPS (SPEC-0013 C1): the TLS handshake runs
		// under the server's header and read timeouts.
		ln = tls.NewListener(ln, tlscert.ServerConfig(a.tls))
		scheme = "https"
	}
	h := a.Config.HTTP
	baseCtx, cancelBase := context.WithCancel(context.Background())
	srv := &http.Server{
		Handler:           a.API.Handler(),
		ReadHeaderTimeout: h.ReadHeaderTimeout.D(),
		ReadTimeout:       h.ReadTimeout.D(),
		WriteTimeout:      h.WriteTimeout.D(),
		IdleTimeout:       h.IdleTimeout.D(),
		MaxHeaderBytes:    64 << 10,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
		ErrorLog:          log.New(&serverErrorLog{log: a.Log, now: time.Now}, "", 0),
		// HTTP/1.1 only, also over TLS.
		TLSNextProto: map[string]func(*http.Server, *tls.Conn, http.Handler){},
	}
	if err := a.listenLocal(ctx, wg, baseCtx); err != nil {
		_ = ln.Close()
		cancelBase()
		return fmt.Errorf("local socket %s: %w", a.Config.SocketPath(), err)
	}
	addr := ln.Addr().String()
	if err := os.WriteFile(a.Config.HTTPAddrPath(), []byte(scheme+"://"+addr+"\n"), 0o600); err != nil {
		a.Log.Warn("write http.addr", "err", err)
	}
	a.Log.Info("http listening", "addr", addr, "tls", a.tls != nil)
	wg.Add(2)
	go func() {
		defer wg.Done()
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			a.Log.Error("http server stopped", "err", err)
		}
	}()
	go func() {
		defer wg.Done()
		<-ctx.Done()
		cancelBase()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
		_ = os.Remove(a.Config.HTTPAddrPath())
	}()
	return nil
}

// listenLocal serves the API on the local unix socket (mode 0600): the
// local channel of SPEC-0005 3.3, authenticated by the peer's uid.
func (a *App) listenLocal(ctx context.Context, wg *sync.WaitGroup, baseCtx context.Context) error {
	path := a.Config.SocketPath()
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return fmt.Errorf("%s exists and is not a socket", path)
		}
		_ = os.Remove(path) // left by a manager that did not exit cleanly (we hold the lock)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return err
	}
	h := a.Config.HTTP
	srv := &http.Server{
		Handler:           a.API.LocalHandler(os.Getuid()),
		ReadHeaderTimeout: h.ReadHeaderTimeout.D(),
		ReadTimeout:       h.ReadTimeout.D(),
		WriteTimeout:      h.WriteTimeout.D(),
		IdleTimeout:       h.IdleTimeout.D(),
		MaxHeaderBytes:    64 << 10,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
		ConnContext: func(c context.Context, conn net.Conn) context.Context {
			if uid, ok := peerUID(conn); ok {
				return api.WithPeerUID(c, uid)
			}
			return c
		},
		ErrorLog: slog.NewLogLogger(a.Log.Handler(), slog.LevelWarn),
	}
	a.Log.Info("local socket listening", "path", path)
	wg.Add(2)
	go func() {
		defer wg.Done()
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			a.Log.Error("local socket server stopped", "err", err)
		}
	}()
	go func() {
		defer wg.Done()
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
		_ = os.Remove(path)
	}()
	return nil
}

func (a *App) closeStores() {
	if a.State != nil {
		_ = a.State.Close()
		a.State = nil
	}
	if a.lock != nil {
		_ = unix.Flock(int(a.lock.Fd()), unix.LOCK_UN)
		_ = a.lock.Close()
		a.lock = nil
	}
}
