// Package alert is the alerting subsystem of SPEC-0006: built-in rules
// evaluated from the event bus, the alert lifecycle (pending, firing,
// acknowledged, resolved) persisted in SQLite, suppression and silences,
// routing to notification channels with retries, 10-second coalescing,
// quiet hours with a morning digest, and the boot report.
//
// The manager is a single loop: bus events, ticks and API operations are
// processed one at a time by Run, so the alert state needs no locks; API
// readers get copies published under a small mutex. Notifications are
// delivered by their own goroutines and never block the loop.
package alert

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/events"
	"github.com/Aimang2002/elysian/internal/probe"
	"github.com/Aimang2002/elysian/internal/registry"
)

// Secrets is the secret source the manager uses: lookups for notifiers and
// "configured or not" for the settings page.
type Secrets interface {
	core.SecretSource
	Configured(names ...string) (map[string]bool, error)
}

// Units is the unit table as the manager sees it.
type Units interface {
	UnitSource
	GetByName(name string) (registry.View, bool)
}

// Options configures the manager.
type Options struct {
	// Home is ELYSIAN_HOME (alerts.d, notify.yaml).
	Home      string
	Store     core.AlertStore
	Boots     core.BootStore
	Bus       *events.Bus
	Clock     core.Clock
	Logger    *slog.Logger
	Units     Units
	Providers ProviderStates
	Disk      DiskSource
	// Storage is the panel's data disk guard (data_disk_low, SPEC-0013
	// A5); nil: the rule raises nothing.
	Storage core.StorageGuard
	// Host is the host sampler of the host rules (SPEC-0008 3.4); nil:
	// they raise nothing.
	Host      HostSource
	Notifiers *core.Registry[core.NotifierFactory]
	Secrets   Secrets
	// AccessProbe runs access checks (default probe.CheckAccess).
	AccessProbe AccessProbe
	// Location is the server time zone of quiet hours and messages.
	Location *time.Location
	// Approvals reads approval tickets for their reminders (SPEC-0007
	// 3.2); nil sends none.
	Approvals core.ApprovalStore
	// Jobs and Responders run the runbooks (SPEC-0007 3.6); nil: no
	// automatic remediation.
	Jobs       core.JobSubmitter
	Responders *core.Registry[core.Responder]

	// The current boot: its id, whether this manager start is its first
	// (NewBoot), whether it is still being tracked (BootSettled false
	// means the grace period is on), and whether the previous manager run
	// ended without a clean shutdown.
	BootID          string
	NewBoot         bool
	BootSettled     bool
	UncleanShutdown bool

	// Timing; zero values take the defaults in brackets.
	Tick           time.Duration // loop tick [1s]
	ResyncInterval time.Duration // full re-evaluation and disk sampling [1m]
	AccessInterval time.Duration // access_check probes [30s]
	Coalesce       time.Duration // merge window per channel [10s]
	StartupDelay   time.Duration // before the first full re-evaluation [15s]
	RetryBase      time.Duration // first retry delay, doubled each time [2s]
	Retries        int           // retries after the first attempt [3]
	SendTimeout    time.Duration // one delivery attempt [15s]
	RepeatCritical time.Duration // reminder interval [30m]
	RepeatWarning  time.Duration // reminder interval [2h]
	// After a manager restart, an alert loaded from the database is not
	// resolved during RestartHold [2m] (health checks have not run yet),
	// and a flapping one not during FlapHold [10m, the flapping window]:
	// the restart history that made it flap is not kept across restarts.
	// A negative value turns the hold off.
	RestartHold time.Duration
	FlapHold    time.Duration
}

// ChannelStatus is a channel's latest delivery result.
type ChannelStatus struct {
	LastAt              time.Time `json:"last_at,omitzero"`
	LastOK              bool      `json:"last_ok"`
	LastError           string    `json:"last_error,omitempty"`
	ConsecutiveFailures int       `json:"consecutive_failures"`
}

type op struct {
	fn   func(now time.Time)
	done chan struct{}
}

type queued struct {
	msg  core.Message
	refs map[string]notifyKind // alert id -> why
}

type queue struct {
	first time.Time
	items []queued
}

// Manager runs the alerting subsystem.
type Manager struct {
	opts   Options
	log    *slog.Logger
	evals  map[string]core.AlertEvaluator
	access *accessRule
	ops    chan op
	sub    *events.Subscription

	// Owned by the loop (Run).
	rules        []core.AlertRule
	ruleProblems []string
	cfg          NotifyConfig
	cfgErr       error
	alerts       map[string]*core.Alert // active alerts by fingerprint
	hold         map[string]time.Time   // loaded alerts not resolved before
	silences     []core.Silence
	bootActive   bool
	queues       map[string]*queue
	nextResync   time.Time
	// started: start ran (Run runs again after a recovered panic).
	started bool
	// remed is the remediation state of alerts (SPEC-0007 3.6).
	remed map[string]*remediation

	// Published copies for readers.
	mu        sync.Mutex
	snapAlert []core.Alert
	snapRules []core.AlertRule
	snapCfg   NotifyConfig
	snapProbs []string
	snapErr   error

	chMu     sync.Mutex
	chStatus map[string]ChannelStatus

	deliveries sync.WaitGroup
	deliverCtx context.Context
	cancelDel  context.CancelFunc
}

// New creates a manager; Run starts it.
func New(opts Options) *Manager {
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.Clock == nil {
		opts.Clock = core.SystemClock{}
	}
	if opts.Location == nil {
		opts.Location = time.Local
	}
	if opts.AccessProbe == nil {
		opts.AccessProbe = probe.CheckAccess
	}
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&opts.Tick, time.Second)
	def(&opts.ResyncInterval, time.Minute)
	def(&opts.AccessInterval, 30*time.Second)
	def(&opts.Coalesce, 10*time.Second)
	if opts.StartupDelay < 0 {
		opts.StartupDelay = 0
	} else if opts.StartupDelay == 0 {
		opts.StartupDelay = 15 * time.Second
	}
	def(&opts.RetryBase, 2*time.Second)
	if opts.Retries <= 0 {
		opts.Retries = 3
	}
	def(&opts.SendTimeout, 15*time.Second)
	def(&opts.RepeatCritical, 30*time.Minute)
	def(&opts.RepeatWarning, 2*time.Hour)
	def(&opts.RestartHold, 2*time.Minute)
	def(&opts.FlapHold, 10*time.Minute)
	m := &Manager{opts: opts, log: opts.Logger.With("component", "alert"), ops: make(chan op),
		alerts: map[string]*core.Alert{}, hold: map[string]time.Time{}, queues: map[string]*queue{}, remed: map[string]*remediation{}, chStatus: map[string]ChannelStatus{}}
	m.access = newAccessRule(opts.Units)
	m.evals = map[string]core.AlertEvaluator{}
	for _, e := range m.builtinEvaluators() {
		m.evals[e.Kind()] = e
	}
	m.deliverCtx, m.cancelDel = context.WithCancel(core.WithLoops(context.Background(), &core.Loops{Logger: m.log}))
	if opts.Bus != nil {
		// Subscribe now, so that nothing published before Run is missed.
		m.sub = opts.Bus.Subscribe("alert", 4096, loopEvents)
	}
	return m
}

// Evaluators returns the built-in rule kinds (the app registers them in
// its AlertEvaluators registry).
func (m *Manager) Evaluators() []core.AlertEvaluator {
	out := make([]core.AlertEvaluator, 0, len(m.evals))
	for _, r := range BuiltinRules("") {
		out = append(out, m.evals[r.ID])
	}
	return out
}

func (m *Manager) builtinEvaluators() []core.AlertEvaluator {
	u := m.opts.Units
	out := []core.AlertEvaluator{
		&unitRule{kind: RuleUnitDown, units: u, cond: condUnitDown},
		&unitRule{kind: RuleUnitShouldStop, units: u, cond: condShouldStop},
		&unitRule{kind: RuleUnitUnhealthy, units: u, cond: condUnhealthy},
		&unitRule{kind: RuleUnitFlapping, units: u, cond: condFlapping},
		&unitRule{kind: RuleUnitMissing, units: u, cond: condMissing},
		&providerRule{units: u, states: m.opts.Providers},
		&bootRule{units: u, boots: m.opts.Boots, report: m.bootReport},
		managerRule{},
		&diskRule{disk: m.opts.Disk},
		&storageRule{guard: m.opts.Storage},
		m.access,
	}
	for _, r := range newHostRules(m.opts.Host) {
		out = append(out, r)
	}
	return out
}

func newID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

// do runs fn on the loop and waits for it.
func (m *Manager) do(ctx context.Context, fn func(now time.Time)) error {
	o := op{fn: fn, done: make(chan struct{})}
	select {
	case m.ops <- o:
	case <-ctx.Done():
		return core.NewError(core.CodeUnavailable, "the alerting subsystem is not running")
	}
	select {
	case <-o.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

var loopEvents = func() events.Filter {
	types := []core.EventType{core.EventBootStarted, core.EventBootSettled, core.EventDiscoveredChanged, core.EventApprovalCreated, core.EventJobFinished,
		core.EventHostSample}
	for t := range unitEventTypes {
		types = append(types, t)
	}
	return events.TypeFilter(types...)
}()

// Run processes events, ticks and operations until ctx is done.
func (m *Manager) Run(ctx context.Context) {
	sub := m.sub
	if !m.started {
		// A run after a recovered panic (SPEC-0013 A6) keeps the state
		// the loop already holds instead of loading it again.
		m.start(ctx)
		m.started = true
	}
	ticker := m.opts.Clock.NewTicker(m.opts.Tick)
	defer ticker.Stop()
	actx, stopAccess := context.WithCancel(ctx)
	var access sync.WaitGroup
	defer func() { stopAccess(); access.Wait() }()
	core.GoLoop(actx, &access, "alerts.access", m.accessLoop)
	for {
		select {
		case <-ctx.Done():
			m.shutdown()
			stopAccess()
			access.Wait()
			sub.Close()
			return
		case ev, ok := <-sub.C():
			if !ok {
				return
			}
			m.handleEvent(ctx, ev)
		case o := <-m.ops:
			m.runOp(o)
		case <-ticker.C():
			m.tick(ctx, m.opts.Clock.Now())
		}
	}
}

// runOp runs an operation of the loop; its caller is released even when
// the operation panics.
func (m *Manager) runOp(o op) {
	defer close(o.done)
	o.fn(m.opts.Clock.Now())
	m.snapshot()
}

func (m *Manager) shutdown() {
	ctx := context.Background()
	for ch, q := range m.queues {
		m.flush(ctx, ch, q)
	}
	m.queues = map[string]*queue{}
	done := make(chan struct{})
	go func() { m.deliveries.Wait(); close(done) }()
	t := time.NewTimer(5 * time.Second)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
		m.cancelDel()
		<-done
	}
	m.cancelDel()
}

func (m *Manager) start(ctx context.Context) {
	now := m.opts.Clock.Now()
	m.loadConfig()
	if sl, err := m.opts.Store.ListSilences(ctx); err == nil {
		m.silences = sl
	} else {
		m.log.Error("load silences", "err", err)
	}
	active, err := m.opts.Store.ListAlerts(ctx, core.AlertQuery{States: []core.AlertState{core.AlertFiring, core.AlertAcknowledged}})
	if err != nil {
		m.log.Error("load active alerts", "err", err)
	}
	for i := len(active) - 1; i >= 0; i-- { // oldest first; a newer duplicate wins
		a := active[i]
		m.alerts[a.Fingerprint] = &a
		hold := m.opts.RestartHold
		if a.RuleID == RuleUnitFlapping {
			hold = m.opts.FlapHold
		}
		if hold > 0 {
			m.hold[a.Fingerprint] = now.Add(hold)
		}
	}
	m.loadChannelStatus(ctx)
	m.bootActive = !m.opts.BootSettled
	if !m.opts.NewBoot && m.opts.UncleanShutdown {
		if r, ok := m.rule(RuleManagerRestarted); ok {
			m.apply(ctx, r, core.AlertSignal{Fingerprint: fingerprint(RuleManagerRestarted, "manager"), RuleID: RuleManagerRestarted,
				Target: "manager", Active: true, ReasonCode: "unclean_exit",
				Summary: "管理器上次没有正常退出（崩溃或被强制结束），已被重新拉起"}, now)
		}
	}
	m.initDigest(ctx, now)
	m.nextResync = now.Add(m.opts.StartupDelay)
	if m.opts.StartupDelay == 0 {
		m.resync(ctx, now)
	}
	m.sweep(ctx, now)
	m.log.Info("alerting started", "active", len(m.alerts), "rules", len(m.rules), "boot_grace", m.bootActive)
	m.snapshot()
}

// loadConfig (re)reads alerts.d and notify.yaml.
func (m *Manager) loadConfig() {
	m.rules, m.ruleProblems = loadRules(m.opts.Home)
	for _, p := range m.ruleProblems {
		m.log.Warn("alert rule file skipped", "problem", p)
	}
	m.cfg, m.cfgErr = loadNotifyConfig(m.opts.Home)
	if m.cfgErr != nil {
		m.log.Error("notify config", "err", m.cfgErr)
	}
}

func (m *Manager) rule(id string) (core.AlertRule, bool) {
	for _, r := range m.rules {
		if r.ID == id {
			return r, true
		}
	}
	return core.AlertRule{}, false
}

func (m *Manager) snapshot() {
	list := make([]core.Alert, 0, len(m.alerts))
	for _, a := range m.alerts {
		c := *a
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].StartsAt.After(list[j].StartsAt) })
	m.mu.Lock()
	m.snapAlert = list
	m.snapRules = slices.Clone(m.rules)
	m.snapCfg = m.cfg
	m.snapProbs = slices.Clone(m.ruleProblems)
	m.snapErr = m.cfgErr
	m.mu.Unlock()
}

// --- events and signals ------------------------------------------------------------

func (m *Manager) handleEvent(ctx context.Context, ev core.Event) {
	now := m.opts.Clock.Now()
	switch ev.Type {
	case core.EventBootStarted:
		m.bootActive = true
	case core.EventBootSettled:
		m.bootActive = false
		m.onBootSettled(ctx, ev, now)
	case core.EventApprovalCreated:
		m.onApprovalCreated(ctx, ev, now)
		m.snapshot()
		return
	case core.EventJobFinished:
		m.onJobFinished(ctx, ev, now)
		return
	}
	for _, r := range m.rules {
		e, ok := m.evals[r.Kind]
		if !ok {
			continue
		}
		sigs, err := e.Evaluate(ctx, r, ev)
		if err != nil {
			m.log.Warn("evaluate rule", "rule", r.ID, "err", err)
			continue
		}
		for _, s := range sigs {
			m.apply(ctx, r, s, now)
		}
		if _, complete := e.(resyncLike); complete && sigs != nil {
			m.resolveMissing(ctx, r, sigs, now)
		}
	}
	m.sweep(ctx, now)
	m.snapshot()
}

// apply turns one signal into lifecycle changes.
func (m *Manager) apply(ctx context.Context, r core.AlertRule, s core.AlertSignal, now time.Time) {
	a := m.alerts[s.Fingerprint]
	if !r.Enabled {
		s.Active = false
	}
	if !s.Active {
		if a == nil {
			return
		}
		if until, held := m.hold[s.Fingerprint]; held && r.Enabled && now.Before(until) {
			return // loaded at start-up: the state behind it is not known yet
		}
		delete(m.hold, s.Fingerprint)
		if a.State == core.AlertPending {
			delete(m.alerts, s.Fingerprint) // pending alerts leave no record
			return
		}
		m.resolve(ctx, a, now)
		return
	}
	delete(m.hold, s.Fingerprint)
	sev := s.Severity
	if sev == "" {
		sev = r.Severity
	}
	if a == nil {
		a = &core.Alert{ID: newID("al_"), Fingerprint: s.Fingerprint, RuleID: r.ID, Unit: s.Unit, Target: s.Target,
			Severity: sev, State: core.AlertPending, Summary: s.Summary, ReasonCode: s.ReasonCode,
			ReasonParams: s.ReasonParams, Labels: s.Labels, StartsAt: now}
		m.alerts[s.Fingerprint] = a
		m.publish(core.EventAlertPending, a, nil)
		if r.For.D() <= 0 {
			m.fire(ctx, a, now)
		}
		return
	}
	worsened := s.Renotify && s.ReasonCode != a.ReasonCode
	changed := a.Summary != s.Summary || a.ReasonCode != s.ReasonCode || !maps.Equal(a.ReasonParams, s.ReasonParams)
	a.Summary, a.ReasonCode, a.ReasonParams = s.Summary, s.ReasonCode, s.ReasonParams
	if s.Labels != nil {
		a.Labels = s.Labels
	}
	if sev != a.Severity {
		raised := sev.Rank() > a.Severity.Rank()
		a.Severity = sev
		changed = true
		if a.State != core.AlertPending && raised {
			m.timeline(ctx, core.AlertTimelineEntry{AlertID: a.ID, Time: now, Kind: core.TimelineEscalated, Detail: string(sev)})
			if a.State == core.AlertFiring && a.Notifications > 0 && a.Suppressed == nil && a.SilencedBy == "" {
				m.notify(ctx, a, notifyEscalated, now)
				worsened = false
			}
		}
	}
	// The condition got worse without a severity change (power_on_battery:
	// the battery runs low): notify again (SPEC-0008 3.4).
	if worsened && a.State == core.AlertFiring && a.Notifications > 0 && a.Suppressed == nil && a.SilencedBy == "" {
		m.notify(ctx, a, notifyWorsened, now)
	}
	if changed && a.State != core.AlertPending {
		m.save(ctx, a)
	}
}

// resolveMissing resolves the rule's active alerts that sigs (a complete
// evaluation) does not report as active.
func (m *Manager) resolveMissing(ctx context.Context, r core.AlertRule, sigs []core.AlertSignal, now time.Time) {
	active := map[string]bool{}
	for _, s := range sigs {
		if s.Active {
			active[s.Fingerprint] = true
		}
	}
	for _, fp := range m.sortedFingerprints() {
		a := m.alerts[fp]
		if a.RuleID == r.ID && !active[fp] {
			m.apply(ctx, r, core.AlertSignal{Fingerprint: fp, RuleID: r.ID}, now)
		}
	}
}

func (m *Manager) sortedFingerprints() []string {
	fps := slices.Collect(maps.Keys(m.alerts))
	sort.Slice(fps, func(i, j int) bool {
		a, b := m.alerts[fps[i]], m.alerts[fps[j]]
		if !a.StartsAt.Equal(b.StartsAt) {
			return a.StartsAt.Before(b.StartsAt)
		}
		return fps[i] < fps[j]
	})
	return fps
}

// resync re-evaluates every rule from the current state (and samples the
// disks); rule files edited by hand are picked up here.
func (m *Manager) resync(ctx context.Context, now time.Time) {
	m.rules, m.ruleProblems = loadRules(m.opts.Home)
	for _, r := range m.rules {
		m.resyncRule(ctx, r, now)
	}
	m.sweep(ctx, now)
	m.nextResync = now.Add(m.opts.ResyncInterval)
}

func (m *Manager) resyncRule(ctx context.Context, r core.AlertRule, now time.Time) {
	e, ok := m.evals[r.Kind].(Evaluator)
	if !ok {
		if !r.Enabled { // one-shot rules: disabling resolves them too
			m.resolveMissing(ctx, r, nil, now)
		}
		return
	}
	var sigs []core.AlertSignal
	if r.Enabled {
		sigs = e.Resync(ctx, r)
	}
	for _, s := range sigs {
		m.apply(ctx, r, s, now)
	}
	m.resolveMissing(ctx, r, sigs, now)
}

func (m *Manager) fire(ctx context.Context, a *core.Alert, now time.Time) {
	a.State, a.FiredAt = core.AlertFiring, now
	m.save(ctx, a)
	m.timeline(ctx, core.AlertTimelineEntry{AlertID: a.ID, Time: a.StartsAt, Kind: core.TimelinePending, Detail: a.Summary})
	m.timeline(ctx, core.AlertTimelineEntry{AlertID: a.ID, Time: now, Kind: core.TimelineFired, Detail: string(a.Severity)})
	m.publish(core.EventAlertFired, a, nil)
}

// sweep runs deliveryCheck on every active alert. It runs after a batch of
// changes, so that alerts firing together see each other (dependency
// suppression does not depend on the order they fired in).
func (m *Manager) sweep(ctx context.Context, now time.Time) {
	for _, fp := range m.sortedFingerprints() {
		if a, ok := m.alerts[fp]; ok {
			m.deliveryCheck(ctx, a, now)
		}
	}
}

func (m *Manager) resolve(ctx context.Context, a *core.Alert, now time.Time) {
	a.State, a.ResolvedAt = core.AlertResolved, now
	m.save(ctx, a)
	m.timeline(ctx, core.AlertTimelineEntry{AlertID: a.ID, Time: now, Kind: core.TimelineResolved})
	m.publish(core.EventAlertResolved, a, nil)
	delete(m.alerts, a.Fingerprint)
	if a.Notifications > 0 && a.SilencedBy == "" && !oneShot(a.RuleID) {
		m.notify(ctx, a, notifyRecovery, now)
	}
}

func (m *Manager) save(ctx context.Context, a *core.Alert) {
	if err := m.opts.Store.SaveAlert(ctx, *a); err != nil {
		m.log.Error("save alert", "alert", a.ID, "err", err)
	}
}

func (m *Manager) timeline(ctx context.Context, e core.AlertTimelineEntry) {
	if err := m.opts.Store.AppendAlertTimeline(ctx, e); err != nil {
		m.log.Error("alert timeline", "alert", e.AlertID, "err", err)
	}
}

func (m *Manager) publish(t core.EventType, a *core.Alert, extra map[string]any) {
	if m.opts.Bus == nil {
		return
	}
	data := map[string]any{"alert_id": a.ID, "rule": a.RuleID, "severity": string(a.Severity), "target": a.Target,
		"state": string(a.State), "summary": a.Summary}
	for k, v := range extra {
		data[k] = v
	}
	m.opts.Bus.Publish(core.Event{Type: t, Unit: a.Unit, Data: data})
}

// --- ticks ---------------------------------------------------------------------------

func (m *Manager) tick(ctx context.Context, now time.Time) {
	for _, fp := range m.sortedFingerprints() {
		a := m.alerts[fp]
		if a.State != core.AlertPending {
			continue
		}
		if r, ok := m.rule(a.RuleID); ok && now.Sub(a.StartsAt) >= r.For.D() {
			m.fire(ctx, a, now)
		}
	}
	m.sweep(ctx, now)
	m.silences = slices.DeleteFunc(m.silences, func(s core.Silence) bool { return !s.EndsAt.After(now) })
	if !now.Before(m.nextResync) {
		m.resync(ctx, now)
	}
	for _, ch := range slices.Sorted(maps.Keys(m.queues)) {
		q := m.queues[ch]
		if now.Sub(q.first) >= m.opts.Coalesce {
			delete(m.queues, ch)
			m.flush(ctx, ch, q)
		}
	}
	m.digest(ctx, now)
	m.approvalDigest(ctx, now)
	m.remediate(ctx, now)
	m.snapshot()
}

// Tick runs one tick now (tests drive the loop with a manual clock).
func (m *Manager) Tick(ctx context.Context) error {
	return m.do(ctx, func(now time.Time) { m.tick(ctx, now) })
}

// Signal applies a signal as if an evaluator had produced it (tests).
func (m *Manager) Signal(ctx context.Context, s core.AlertSignal) error {
	return m.do(ctx, func(now time.Time) {
		if r, ok := m.rule(s.RuleID); ok {
			m.apply(ctx, r, s, now)
			m.sweep(ctx, now)
		}
	})
}

// Resync re-evaluates every rule now.
func (m *Manager) Resync(ctx context.Context) error {
	return m.do(ctx, func(now time.Time) { m.resync(ctx, now) })
}

// suppression says why a firing alert is not notified on its own.
func (m *Manager) suppression(a *core.Alert) *core.AlertSuppression {
	if !unitRuleKind(a.RuleID) || a.Unit.IsZero() {
		return nil
	}
	if m.bootActive {
		return &core.AlertSuppression{Code: "boot_grace"}
	}
	v, ok := m.opts.Units.Get(a.Unit)
	if !ok {
		return nil
	}
	for _, d := range v.Unit.Spec.DependsOn {
		dv, ok := m.opts.Units.GetByName(core.DependencyName(d))
		if !ok {
			continue
		}
		for _, fp := range m.sortedFingerprints() {
			b := m.alerts[fp]
			if b.Unit == dv.ID && unitRuleKind(b.RuleID) && (b.State == core.AlertFiring || b.State == core.AlertAcknowledged) {
				return &core.AlertSuppression{Code: "dependency", Unit: dv.ID.String(), AlertID: b.ID}
			}
		}
	}
	return nil
}

func silenceMatches(s core.Silence, a *core.Alert) bool {
	in := func(list []string, v string) bool { return len(list) == 0 || slices.Contains(list, v) }
	provider := a.Unit.Provider
	if a.RuleID == RuleProviderUnavailable {
		provider = a.Target
	}
	return in(s.Match.Units, a.Unit.String()) && in(s.Match.Providers, provider) && in(s.Match.Rules, a.RuleID) &&
		(len(s.Match.Severities) == 0 || slices.Contains(s.Match.Severities, a.Severity))
}

func (m *Manager) silenceFor(a *core.Alert, now time.Time) string {
	for _, s := range m.silences {
		if !now.Before(s.StartsAt) && now.Before(s.EndsAt) && silenceMatches(s, a) {
			return s.ID
		}
	}
	return ""
}

func (m *Manager) repeat(s core.Severity) time.Duration {
	switch s {
	case core.SeverityCritical:
		return m.opts.RepeatCritical
	case core.SeverityWarning:
		return m.opts.RepeatWarning
	}
	return 0
}

// deliveryCheck updates a firing alert's suppression and silence and sends
// its first notification or a due reminder.
func (m *Manager) deliveryCheck(ctx context.Context, a *core.Alert, now time.Time) {
	if a.State != core.AlertFiring {
		return
	}
	sup := m.suppression(a)
	sil := m.silenceFor(a, now)
	supChanged := (sup == nil) != (a.Suppressed == nil) || (sup != nil && *sup != *a.Suppressed)
	if supChanged || sil != a.SilencedBy {
		newlySuppressed := sup != nil && (a.Suppressed == nil || *sup != *a.Suppressed)
		newlySilenced := sil != "" && sil != a.SilencedBy
		a.Suppressed, a.SilencedBy = sup, sil
		m.save(ctx, a)
		if newlySuppressed {
			m.timeline(ctx, core.AlertTimelineEntry{AlertID: a.ID, Time: now, Kind: core.TimelineSuppressed, Detail: sup.Code + " " + sup.Unit})
			m.publish(core.EventAlertSuppressed, a, map[string]any{"code": sup.Code, "by_unit": sup.Unit})
		}
		if newlySilenced {
			m.timeline(ctx, core.AlertTimelineEntry{AlertID: a.ID, Time: now, Kind: core.TimelineSilenced, Detail: sil})
			m.publish(core.EventAlertSuppressed, a, map[string]any{"code": "silenced", "silence_id": sil})
		}
	}
	if sup != nil || sil != "" {
		return
	}
	if a.LastNotifiedAt.IsZero() {
		m.notify(ctx, a, notifyFired, now)
		return
	}
	if iv := m.repeat(a.Severity); iv > 0 && now.Sub(a.LastNotifiedAt) >= iv {
		m.notify(ctx, a, notifyReminder, now)
	}
}

// --- acknowledging ---------------------------------------------------------------------

// Ack acknowledges a firing alert. One-shot alerts (manager_restarted) are
// resolved by it.
func (m *Manager) Ack(ctx context.Context, id, actor string) (core.Alert, error) {
	var out core.Alert
	var opErr error
	err := m.do(ctx, func(now time.Time) {
		for _, a := range m.alerts {
			if a.ID != id {
				continue
			}
			switch a.State {
			case core.AlertPending:
				opErr = core.Errorf(core.CodeConflict, "alert %s is still pending", id)
				return
			case core.AlertAcknowledged:
				out = *a
				return
			}
			a.State, a.AcknowledgedAt, a.AcknowledgedBy = core.AlertAcknowledged, now, actor
			m.save(ctx, a)
			m.timeline(ctx, core.AlertTimelineEntry{AlertID: a.ID, Time: now, Kind: core.TimelineAcknowledged, Actor: actor})
			m.publish(core.EventAlertAcknowledged, a, map[string]any{"by": actor})
			if oneShot(a.RuleID) {
				m.resolve(ctx, a, now)
			}
			out = *a
			return
		}
		got, err := m.opts.Store.GetAlert(ctx, id)
		if err != nil {
			opErr = err
			return
		}
		opErr = core.Errorf(core.CodeConflict, "alert %s is already %s", id, got.State)
	})
	if err != nil {
		return core.Alert{}, err
	}
	return out, opErr
}

// --- notifications ----------------------------------------------------------------------

// quiet reports whether now is inside the quiet hours.
func (m *Manager) quiet(now time.Time) bool {
	_, _, in, ok := quietWindow(m.cfg.QuietHours, now.In(m.opts.Location))
	return ok && in
}

// notify queues a notification about a (or holds it for the digest).
func (m *Manager) notify(ctx context.Context, a *core.Alert, kind notifyKind, now time.Time) {
	msg := m.alertMessage(*a, kind, now, m.cfg.PublicURL)
	a.LastNotifiedAt = now
	a.Notifications++
	defer m.save(ctx, a)
	if m.quiet(now) && a.Severity != core.SeverityCritical {
		m.timeline(ctx, core.AlertTimelineEntry{AlertID: a.ID, Time: now, Kind: core.TimelineHeld,
			Reminder: kind == notifyReminder, Recovery: kind == notifyRecovery})
		return
	}
	provider := a.Unit.Provider
	if a.RuleID == RuleProviderUnavailable {
		provider = a.Target
	}
	chans, skipped := m.routeChannels(a.Severity, a.RuleID, provider, a.Unit.String())
	for _, name := range slices.Sorted(maps.Keys(skipped)) {
		m.timeline(ctx, core.AlertTimelineEntry{AlertID: a.ID, Time: now, Kind: core.TimelineChannelSkipped, Channel: name, Detail: skipped[name]})
	}
	if len(chans) == 0 {
		detail := "no_route"
		if len(skipped) > 0 {
			detail = "no_available_channel"
		}
		m.timeline(ctx, core.AlertTimelineEntry{AlertID: a.ID, Time: now, Kind: core.TimelineNoChannel, Detail: detail,
			Reminder: kind == notifyReminder, Recovery: kind == notifyRecovery})
		return
	}
	for _, ch := range chans {
		m.enqueue(ch, queued{msg: msg, refs: map[string]notifyKind{a.ID: kind}}, now)
	}
}

// routeChannels returns the available channels of the routes matching a
// notification, and the matching channels skipped with their reasons.
func (m *Manager) routeChannels(sev core.Severity, rule, provider, unit string) ([]string, map[string]string) {
	in := func(list []string, v string) bool { return len(list) == 0 || slices.Contains(list, v) }
	want := map[string]bool{}
	for _, r := range m.cfg.Routes {
		if (len(r.Match.Severities) == 0 || slices.Contains(r.Match.Severities, sev)) && in(r.Match.Rules, rule) &&
			in(r.Match.Providers, provider) && in(r.Match.Units, unit) {
			// A route naming the boot report or the test matches only them.
			if len(r.Match.Rules) == 0 && (rule == RuleBootReport || rule == RuleTest) && len(r.Match.Severities) == 0 {
				continue
			}
			for _, c := range r.Channels {
				want[c] = true
			}
		}
	}
	var out []string
	skipped := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		cfg, ok := m.channel(name)
		if !ok {
			skipped[name] = "undefined"
			continue
		}
		if ok, why := m.available(cfg); !ok {
			skipped[name] = why
			continue
		}
		out = append(out, name)
	}
	return out, skipped
}

func (m *Manager) channel(name string) (core.ChannelConfig, bool) {
	for _, c := range m.cfg.Channels {
		if c.Name == name {
			return c, true
		}
	}
	return core.ChannelConfig{}, false
}

// available reports whether a channel can be used now, and why not.
// Reasons: disabled, unknown_type, invalid, secrets_file, secret_missing,
// dependency_missing, dependency_down.
func (m *Manager) available(c core.ChannelConfig) (bool, string) {
	if c.Disabled {
		return false, "disabled"
	}
	f, ok := m.opts.Notifiers.Get(c.Type)
	if !ok {
		return false, "unknown_type"
	}
	if _, err := f.New(c, nil); err != nil {
		return false, "invalid"
	}
	if c.SecretRef != "" && m.opts.Secrets != nil {
		got, err := m.opts.Secrets.Configured(c.SecretRef)
		if err != nil {
			return false, "secrets_file"
		}
		if !got[c.SecretRef] {
			return false, "secret_missing"
		}
	} else if f.NeedsSecret() {
		return false, "secret_missing"
	}
	if c.DependsOnUnit != "" {
		id, err := core.ParseUnitID(c.DependsOnUnit)
		if err != nil {
			return false, "invalid"
		}
		v, ok := m.opts.Units.Get(id)
		if !ok {
			return false, "dependency_missing"
		}
		if v.Status.Phase != core.PhaseRunning {
			return false, "dependency_down"
		}
	}
	return true, ""
}

func (m *Manager) enqueue(ch string, q queued, now time.Time) {
	b := m.queues[ch]
	if b == nil {
		b = &queue{first: now}
		m.queues[ch] = b
	}
	b.items = append(b.items, q)
}

// flush starts the delivery of a channel's queued messages as one.
func (m *Manager) flush(ctx context.Context, ch string, q *queue) {
	cfg, ok := m.channel(ch)
	if !ok || len(q.items) == 0 {
		return
	}
	f, ok := m.opts.Notifiers.Get(cfg.Type)
	if !ok {
		return
	}
	n, err := f.New(cfg, m.opts.Secrets)
	if err != nil {
		return
	}
	msgs := make([]core.Message, 0, len(q.items))
	refs := map[string]notifyKind{}
	for _, it := range q.items {
		msgs = append(msgs, it.msg)
		for id, k := range it.refs {
			refs[id] = k
		}
	}
	msg := merge(msgs, m.opts.Location)
	m.deliveries.Add(1)
	go func() {
		defer m.deliveries.Done()
		// A panic while sending (a notifier's bug) loses this message,
		// not the panel (SPEC-0013 A6).
		core.Guard(m.deliverCtx, "alerts.deliver", func(ctx context.Context) { m.deliver(ctx, ch, n, msg, refs) })
	}()
}

// sleep waits d on the injectable clock.
func (m *Manager) sleep(ctx context.Context, d time.Duration) bool {
	done := make(chan struct{})
	t := m.opts.Clock.AfterFunc(d, func() { close(done) })
	select {
	case <-done:
		return true
	case <-ctx.Done():
		t.Stop()
		return false
	}
}

// send makes up to 1+Retries attempts with exponential backoff.
func (m *Manager) send(ctx context.Context, n core.Notifier, msg core.Message, retries int) error {
	var err error
	for attempt := 0; attempt <= retries; attempt++ {
		if attempt > 0 && !m.sleep(ctx, m.opts.RetryBase<<(attempt-1)) {
			return ctx.Err()
		}
		sctx, cancel := context.WithTimeout(ctx, m.opts.SendTimeout)
		err = n.Send(sctx, msg)
		cancel()
		if err == nil {
			return nil
		}
	}
	return err
}

func (m *Manager) deliver(ctx context.Context, ch string, n core.Notifier, msg core.Message, refs map[string]notifyKind) {
	err := m.send(ctx, n, msg, m.opts.Retries)
	now := m.opts.Clock.Now()
	m.recordResult(ctx, ch, err, now)
	ids := slices.Sorted(maps.Keys(refs))
	for _, id := range ids {
		e := core.AlertTimelineEntry{AlertID: id, Time: now, Kind: core.TimelineNotified, Channel: ch,
			Reminder: refs[id] == notifyReminder, Recovery: refs[id] == notifyRecovery}
		if err != nil {
			e.Kind, e.Detail = core.TimelineNotifyFailed, err.Error()
		}
		if id != "" {
			m.timeline(ctx, e)
		}
	}
	if err != nil {
		m.log.Warn("notification failed", "channel", ch, "err", err)
		if m.opts.Bus != nil {
			var alertIDs []string
			for _, id := range ids {
				if id != "" {
					alertIDs = append(alertIDs, id)
				}
			}
			m.opts.Bus.Publish(core.Event{Type: core.EventNotifyFailed, Data: map[string]any{"channel": ch, "error": err.Error(), "alert_ids": alertIDs}})
		}
	}
}

func (m *Manager) recordResult(ctx context.Context, ch string, err error, now time.Time) {
	m.chMu.Lock()
	st := m.chStatus[ch]
	st.LastAt, st.LastOK, st.LastError = now, err == nil, ""
	if err != nil {
		st.LastError = err.Error()
		st.ConsecutiveFailures++
	} else {
		st.ConsecutiveFailures = 0
	}
	m.chStatus[ch] = st
	m.chMu.Unlock()
	if b, jerr := json.Marshal(st); jerr == nil {
		if err := m.opts.Store.SetAlertMeta(context.WithoutCancel(ctx), "channel:"+ch, string(b)); err != nil {
			m.log.Error("save channel status", "channel", ch, "err", err)
		}
	}
}

func (m *Manager) loadChannelStatus(ctx context.Context) {
	for _, c := range m.cfg.Channels {
		v, ok, err := m.opts.Store.GetAlertMeta(ctx, "channel:"+c.Name)
		if err != nil || !ok {
			continue
		}
		var st ChannelStatus
		if json.Unmarshal([]byte(v), &st) == nil {
			m.chMu.Lock()
			m.chStatus[c.Name] = st
			m.chMu.Unlock()
		}
	}
}

// --- boot report and quiet-hours digest ---------------------------------------------

const (
	metaDigest     = "digest_last_end"
	metaHeldReport = "held_boot_report"
)

// onBootSettled sends the boot report of a session where every unit became
// ready (info, routed by the boot_report rule); a session with units not
// ready raises boot_not_ready instead, whose message is the report.
func (m *Manager) onBootSettled(ctx context.Context, ev core.Event, now time.Time) {
	id, _ := ev.Data["boot_id"].(string)
	if id == "" || m.opts.Boots == nil {
		return
	}
	b, err := m.opts.Boots.GetBoot(ctx, id)
	if err != nil || b.Summary == nil || b.Summary.NotReady > 0 {
		return
	}
	title := fmt.Sprintf("✅ 开机完成 · 全部 %d 个服务就绪", b.Summary.Total)
	if b.Simulated {
		title += "（模拟）"
	}
	msg := core.Message{Title: title, Body: m.bootReport(*b), Severity: core.SeverityInfo, Time: now,
		Labels: map[string]string{"rule": RuleBootReport, "boot_id": b.ID}}
	if m.cfg.PublicURL != "" {
		msg.Links = []core.Link{{Title: "面板", URL: strings.TrimRight(m.cfg.PublicURL, "/") + "/boots/" + b.ID}}
	}
	if m.quiet(now) {
		if err := m.opts.Store.SetAlertMeta(ctx, metaHeldReport, msg.Title+"\n"+msg.Body); err != nil {
			m.log.Error("hold boot report", "err", err)
		}
		return
	}
	chans, _ := m.routeChannels(core.SeverityInfo, RuleBootReport, "", "")
	for _, ch := range chans {
		m.enqueue(ch, queued{msg: msg, refs: map[string]notifyKind{}}, now)
	}
}

func (m *Manager) initDigest(ctx context.Context, now time.Time) {
	if _, ok, err := m.opts.Store.GetAlertMeta(ctx, metaDigest); err != nil || ok {
		return
	}
	_, to, in, ok := quietWindow(m.cfg.QuietHours, now.In(m.opts.Location))
	if !ok {
		return
	}
	if in { // the window running now is summarized when it ends
		to = to.AddDate(0, 0, -1)
	}
	_ = m.opts.Store.SetAlertMeta(ctx, metaDigest, to.UTC().Format(time.RFC3339))
}

// digest sends the morning summary once a quiet window has ended: every
// non-critical alert that fired or resolved inside it, with its current
// state, plus a boot report held during the night.
func (m *Manager) digest(ctx context.Context, now time.Time) {
	from, to, in, ok := quietWindow(m.cfg.QuietHours, now.In(m.opts.Location))
	if !ok || in {
		return
	}
	v, found, err := m.opts.Store.GetAlertMeta(ctx, metaDigest)
	if err != nil {
		return
	}
	if found {
		if last, perr := time.Parse(time.RFC3339, v); perr == nil && !last.Before(to) {
			return
		}
	}
	if err := m.opts.Store.SetAlertMeta(ctx, metaDigest, to.UTC().Format(time.RFC3339)); err != nil {
		return
	}
	list, err := m.opts.Store.AlertsBetween(ctx, from, to)
	if err != nil {
		m.log.Error("digest alerts", "err", err)
		return
	}
	held, _, _ := m.opts.Store.GetAlertMeta(ctx, metaHeldReport)
	if held != "" {
		_ = m.opts.Store.SetAlertMeta(ctx, metaHeldReport, "")
	}
	var lines []string
	refs := map[string]notifyKind{}
	sevs := map[core.Severity]bool{}
	for _, a := range list {
		if a.Severity == core.SeverityCritical {
			continue
		}
		state := a.State
		if cur, ok := m.alerts[a.Fingerprint]; ok && cur.ID == a.ID {
			state = cur.State
		}
		status := map[core.AlertState]string{core.AlertFiring: "仍在告警", core.AlertAcknowledged: "已确认，未恢复",
			core.AlertResolved: "已恢复"}[state]
		if state == core.AlertResolved && !a.ResolvedAt.IsZero() {
			status += "（" + a.ResolvedAt.In(m.opts.Location).Format("15:04") + "）"
		}
		lines = append(lines, fmt.Sprintf("%s %s · %s：%s", severityIcon(a.Severity), m.targetTitle(a), ruleTitle(a.RuleID), status))
		refs[a.ID] = notifyFired
		sevs[a.Severity] = true
	}
	if len(lines) == 0 && held == "" {
		return
	}
	body := strings.Join(lines, "\n")
	if held != "" {
		if body != "" {
			body += "\n\n"
		}
		body += held
	}
	loc := m.opts.Location
	msg := core.Message{Title: fmt.Sprintf("🌙 夜间汇总 · %s–%s · %d 条告警", from.In(loc).Format("15:04"), to.In(loc).Format("15:04"), len(lines)),
		Body: body, Severity: core.SeverityWarning, Time: now, Labels: map[string]string{"rule": "digest"}}
	want := map[string]bool{}
	for s := range sevs {
		chans, _ := m.routeChannels(s, "digest", "", "")
		for _, c := range chans {
			want[c] = true
		}
	}
	if held != "" {
		chans, _ := m.routeChannels(core.SeverityInfo, RuleBootReport, "", "")
		for _, c := range chans {
			want[c] = true
		}
	}
	for _, ch := range slices.Sorted(maps.Keys(want)) {
		m.enqueue(ch, queued{msg: msg, refs: refs}, now)
	}
}

// --- access probes -------------------------------------------------------------------

// accessLoop probes the access_check of access path units and feeds the
// results to access_path_degraded.
func (m *Manager) accessLoop(ctx context.Context) {
	t := m.opts.Clock.NewTicker(m.opts.AccessInterval)
	defer t.Stop()
	for {
		m.probeAccess(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C():
		}
	}
}

func (m *Manager) probeAccess(ctx context.Context) {
	m.mu.Lock()
	var rule core.AlertRule
	for _, r := range m.snapRules {
		if r.ID == RuleAccessPathDegraded {
			rule = r
		}
	}
	m.mu.Unlock()
	if !rule.Enabled {
		return
	}
	ignore, _ := paramStrings(rule.Params, "ignore_proxies")
	probed := false
	for _, v := range m.opts.Units.List() {
		if !v.Unit.Spec.AccessPath || v.Unit.Spec.AccessCheck == nil {
			continue
		}
		res, err := m.opts.AccessProbe(ctx, *v.Unit.Spec.AccessCheck, ignore)
		m.access.record(v.ID, accessResult{down: res.Down, err: err})
		probed = true
	}
	if probed {
		_ = m.do(ctx, func(now time.Time) {
			if r, ok := m.rule(RuleAccessPathDegraded); ok {
				m.resyncRule(ctx, r, now)
				m.sweep(ctx, now)
			}
		})
	}
}
