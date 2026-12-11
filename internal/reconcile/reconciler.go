// Package reconcile implements the reconciler: it keeps the unit table in
// line with the spec store and the providers (event driven, with a periodic
// full resync as a safety net) and submits repair jobs for drifted units.
package reconcile

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/events"
	"github.com/Aimang2002/elysian/internal/probe"
	"github.com/Aimang2002/elysian/internal/registry"
)

// Options configures the reconciler.
type Options struct {
	Node      string
	Units     *registry.Units
	Specs     core.SpecStore
	Providers *core.Registry[core.Provider]
	Health    *probe.Scheduler
	Jobs      core.JobSubmitter
	Bus       *events.Bus
	Clock     core.Clock
	Logger    *slog.Logger
	// Interval of the full resync (default 30s).
	Interval time.Duration
	// ProviderTimeout bounds one provider call (default 10s).
	ProviderTimeout time.Duration
	// RepairBackoff is the minimum time between two automatic repairs of
	// the same unit (default 10s).
	RepairBackoff time.Duration
}

// Reconciler compares desired and observed state.
//
// Repair rules (ADR-0003, overview 7.1):
//   - a unit whose intent is running, whose sync is drifted and whose
//     phase is stopped gets a start job when auto repair is on for it.
//     Exited and failed units are left alone: they ended under their own
//     restart policy, which the reconciler does not override;
//   - a running unit that turns unhealthy with on_unhealthy: restart gets
//     one restart job per unhealthy episode (a new instance starts a new
//     episode).
//
// All repairs are jobs submitted as the system principal "reconciler", so
// they are authorized, persisted and audited like any other change.
type Reconciler struct {
	opts Options
	log  *slog.Logger

	specCh <-chan core.SpecChange
	sub    *events.Subscription
	// retry receives units whose repair found the unit busy (for example
	// the apply job that created it was still running).
	retry chan core.UnitID

	mu        sync.Mutex
	repairAt  map[core.UnitID]time.Time
	unhealthy map[core.UnitID]bool
	// waiting maps units the reconciler would repair to the dependency
	// they wait for.
	waiting map[core.UnitID]string
}

// New creates a reconciler.
func New(opts Options) *Reconciler {
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.Interval <= 0 {
		opts.Interval = 30 * time.Second
	}
	if opts.ProviderTimeout <= 0 {
		opts.ProviderTimeout = 10 * time.Second
	}
	if opts.RepairBackoff <= 0 {
		opts.RepairBackoff = 10 * time.Second
	}
	return &Reconciler{opts: opts, log: opts.Logger.With("component", "reconciler"),
		repairAt: map[core.UnitID]time.Time{}, unhealthy: map[core.UnitID]bool{}, waiting: map[core.UnitID]string{}, retry: make(chan core.UnitID, 256)}
}

// Init loads all specs into the unit table and adopts every unit from its
// provider (re-attaching instances that survived a manager restart). It
// must run before Run and before any job is submitted.
func (r *Reconciler) Init(ctx context.Context) error {
	ch, err := r.opts.Specs.Watch(ctx)
	if err != nil {
		return err
	}
	r.specCh = ch
	r.sub = r.opts.Bus.Subscribe("reconciler", 1024, events.TypeFilter(core.EventUnitHealthChanged, core.EventUnitSyncChanged))
	units, err := r.opts.Specs.List(ctx)
	if err != nil {
		return err
	}
	for _, u := range units {
		r.add(ctx, u)
	}
	for _, p := range r.opts.Specs.Problems(ctx) {
		r.publishProblem(p)
	}
	return nil
}

func (r *Reconciler) publishProblem(p core.SpecProblem) {
	r.opts.Bus.Publish(core.Event{Type: core.EventSpecInvalid, Data: map[string]any{"file": p.File, "errors": p.Errors}})
	r.log.Warn("spec file rejected", "file", p.File, "errors", len(p.Errors))
}

// add puts a unit into the table and adopts it.
func (r *Reconciler) add(ctx context.Context, u core.Unit) {
	id, _ := r.opts.Units.Upsert(u)
	v, _ := r.opts.Units.Get(id)
	p, ok := r.opts.Providers.Get(u.Spec.Provider)
	if !ok {
		r.opts.Units.ObserveError(id, core.Errorf(core.CodeProviderUnavailable, "provider %q is not available", u.Spec.Provider))
		return
	}
	cctx, cancel := context.WithTimeout(ctx, r.opts.ProviderTimeout)
	defer cancel()
	var obs core.Observation
	var err error
	if a, ok := p.(core.Adopter); ok {
		obs, err = a.Adopt(cctx, v.Ref())
	} else {
		obs, err = p.Observe(cctx, v.Ref())
	}
	if err != nil {
		r.opts.Units.ObserveError(id, err)
	} else {
		r.opts.Units.Observe(obs)
	}
	if r.opts.Health != nil {
		r.opts.Health.Set(id, u.Spec.Health)
	}
}

func (r *Reconciler) remove(ctx context.Context, u core.Unit) {
	id := u.ID(r.opts.Node)
	if r.opts.Health != nil {
		r.opts.Health.Set(id, nil)
	}
	if p, ok := r.opts.Providers.Get(u.Spec.Provider); ok {
		if f, ok := p.(core.Forgetter); ok {
			f.Forget(ctx, id)
		}
	}
	r.opts.Units.Remove(ctx, id)
	r.mu.Lock()
	delete(r.repairAt, id)
	delete(r.unhealthy, id)
	delete(r.waiting, id)
	r.mu.Unlock()
}

// Run processes changes until ctx is done.
func (r *Reconciler) Run(ctx context.Context) error {
	obsCh := make(chan core.Observation, 256)
	// The watchers end with this run, also when it panics (it runs again,
	// SPEC-0013 A6); the subscription is closed only when ctx ends.
	wctx, stopWatchers := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() { stopWatchers(); wg.Wait() }()
	for _, name := range r.opts.Providers.Names() {
		p, _ := r.opts.Providers.Get(name)
		if w, ok := p.(core.Watcher); ok {
			core.GoLoop(wctx, &wg, "reconciler.watch."+name, func(ctx context.Context) {
				if err := w.Watch(ctx, obsCh); err != nil {
					r.log.Error("provider watch ended", "provider", name, "err", err)
				}
			})
		}
	}
	r.evaluateAll(ctx)
	ticker := r.opts.Clock.NewTicker(r.opts.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return r.finish()
		case obs := <-obsCh:
			r.opts.Units.Observe(obs)
			r.evaluate(ctx, obs.ID)
			r.evaluateWaiting(ctx, obs.ID)
		case c, ok := <-r.specCh:
			if !ok {
				return r.finish()
			}
			r.applySpec(ctx, c)
		case ev, ok := <-r.sub.C():
			if !ok {
				return r.finish()
			}
			r.evaluate(ctx, ev.Unit)
			r.evaluateWaiting(ctx, ev.Unit)
		case id := <-r.retry:
			r.evaluate(ctx, id)
		case <-ticker.C():
			r.resync(ctx)
		}
	}
}

// finish ends Run normally: the subscription is closed (not when a run
// panics, so that the next run can go on with it).
func (r *Reconciler) finish() error {
	r.sub.Close()
	return nil
}

func (r *Reconciler) applySpec(ctx context.Context, c core.SpecChange) {
	switch c.Kind {
	case core.SpecAdded, core.SpecUpdated:
		r.add(ctx, c.Unit)
		r.evaluate(ctx, c.Unit.ID(r.opts.Node))
	case core.SpecRemoved:
		r.remove(ctx, c.Unit)
	case core.SpecInvalid:
		if c.Problem != nil {
			r.publishProblem(*c.Problem)
		}
	case core.SpecProblemsChanged:
		problems := c.Problems
		if problems == nil {
			problems = []core.SpecProblem{}
		}
		r.opts.Bus.Publish(core.Event{Type: core.EventSpecProblems, Data: map[string]any{"problems": problems, "count": len(problems)}})
	}
}

// resync observes every unit directly, in case an event was missed.
func (r *Reconciler) resync(ctx context.Context) {
	for _, v := range r.opts.Units.List() {
		p, ok := r.opts.Providers.Get(v.Unit.Spec.Provider)
		if !ok {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, r.opts.ProviderTimeout)
		obs, err := p.Observe(cctx, v.Ref())
		cancel()
		if err != nil {
			r.opts.Units.ObserveError(v.ID, err)
		} else {
			r.opts.Units.Observe(obs)
		}
	}
	r.evaluateAll(ctx)
}

func (r *Reconciler) evaluateAll(ctx context.Context) {
	for _, v := range r.opts.Units.List() {
		r.evaluate(ctx, v.ID)
	}
}

func (r *Reconciler) evaluate(ctx context.Context, id core.UnitID) {
	v, ok := r.opts.Units.Get(id)
	if !ok {
		return
	}
	st := v.Status
	h := v.Unit.Spec.Health

	// Dependencies first (SPEC-0005 3.2): a unit to repair whose direct
	// dependencies are not ready waits; a look after they become ready
	// repairs it.
	candidate := st.Intent == core.IntentRunning && st.Sync == core.SyncDrifted && st.Phase == core.PhaseStopped && v.AutoRepair
	waitFor := ""
	if candidate {
		waitFor = r.unready(v)
	}

	r.mu.Lock()
	restart := false
	if st.Health == core.HealthUnhealthy && h != nil && h.EffectiveOnUnhealthy() == core.OnUnhealthyRestart &&
		st.Phase == core.PhaseRunning && st.Intent == core.IntentRunning {
		if !r.unhealthy[id] {
			r.unhealthy[id] = true
			restart = true
		}
	} else if st.Health != core.HealthUnhealthy {
		delete(r.unhealthy, id)
	}
	repair := false
	now := r.opts.Clock.Now()
	if candidate {
		if waitFor == "" {
			if last, ok := r.repairAt[id]; !ok || now.Sub(last) >= r.opts.RepairBackoff {
				r.repairAt[id] = now
				repair = true
			}
		}
	}
	if waitFor != "" {
		r.waiting[id] = waitFor
	} else {
		delete(r.waiting, id)
	}
	r.mu.Unlock()
	r.opts.Units.SetWaiting(id, waitFor)

	if restart {
		r.submit(ctx, core.ActionRestart, id, core.ReasonUnhealthy, core.P("message", st.HealthMessage), "health check failed (on_unhealthy: restart): "+st.HealthMessage)
	}
	if repair {
		r.submit(ctx, core.ActionStart, id, core.ReasonAutoRepair, nil, "auto-repair: intent is running but the unit is stopped")
	}
}

// unready returns the first direct dependency of v that is not ready:
// missing, not running (a completed oneshot counts), or not healthy when
// the dependency's condition is healthy (a unit without a health check
// counts as healthy, as in the job engine). Any provider's unit may be a
// dependency.
func (r *Reconciler) unready(v registry.View) string {
	for _, d := range v.Unit.Spec.DependsOn {
		name := core.DependencyName(d)
		dv, ok := r.opts.Units.GetByName(name)
		if !ok {
			return name
		}
		st := dv.Status
		running := st.Phase == core.PhaseRunning || (st.Phase == core.PhaseExited && st.Completed)
		if !running {
			return name
		}
		if d.EffectiveCondition() == core.ConditionHealthy && st.Health != core.HealthHealthy && st.Health != core.HealthDisabled {
			return name
		}
	}
	return ""
}

// evaluateWaiting looks again at the units waiting for dep.
func (r *Reconciler) evaluateWaiting(ctx context.Context, dep core.UnitID) {
	r.mu.Lock()
	var ids []core.UnitID
	for id, name := range r.waiting {
		if name == dep.Name {
			ids = append(ids, id)
		}
	}
	r.mu.Unlock()
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	for _, id := range ids {
		r.evaluate(ctx, id)
	}
}

func (r *Reconciler) submit(ctx context.Context, action core.Action, id core.UnitID, code core.JobReason, params map[string]string, reason string) {
	pctx := core.WithPrincipal(ctx, core.SystemPrincipal("reconciler"))
	j, err := r.opts.Jobs.Submit(pctx, core.JobRequest{Action: action, Targets: []core.UnitID{id}, Reason: reason, ReasonCode: code, ReasonParams: params})
	switch {
	case core.IsCode(err, core.CodeUnitBusy):
		// Another job holds the unit; forget this attempt and look again
		// shortly instead of waiting for the next full resync.
		r.mu.Lock()
		if action == core.ActionStart {
			delete(r.repairAt, id)
		} else {
			delete(r.unhealthy, id)
		}
		r.mu.Unlock()
		r.log.Debug("repair deferred, unit busy", "unit", id, "action", action)
		r.opts.Clock.AfterFunc(500*time.Millisecond, func() {
			select {
			case r.retry <- id:
			default:
			}
		})
	case err != nil:
		r.log.Error("submit repair job", "unit", id, "action", action, "err", err)
	default:
		r.log.Info("repair job submitted", "unit", id, "action", action, "job", j.ID, "reason", reason)
	}
}
