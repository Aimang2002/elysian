// Package boot tracks boot sessions: it recognizes a new boot of the
// machine by the kernel boot id, resets intents to the specs' enabled
// values on a new boot, starts the enabled units with one boot.start job
// in dependency order and records when every one of them became ready, or
// why not. A settled session's summary is written once and never
// recomputed.
package boot

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/events"
	"github.com/Aimang2002/elysian/internal/registry"
)

// Unit outcomes in a boot session.
const (
	OutcomePending = "pending"
	OutcomeReady   = "ready"
	OutcomeFailed  = "failed"
)

// Jobs is the part of the job engine the tracker uses.
type Jobs interface {
	Submit(ctx context.Context, req core.JobRequest) (*core.Job, error)
	Get(ctx context.Context, id string) (*core.Job, error)
}

// Options configures the tracker.
type Options struct {
	Store   core.BootStore
	Intents core.IntentStore
	Bus     *events.Bus
	Clock   core.Clock
	Logger  *slog.Logger
	// SettleTimeout ends a session even if some units never became ready.
	SettleTimeout time.Duration
	// StablePeriod is how long a unit without a health check must keep
	// running to count as ready (default 10s).
	StablePeriod time.Duration
	// BootID returns the kernel boot id.
	BootID func() (string, error)
	// BootTime returns when the machine booted.
	BootTime func() (time.Time, error)
}

// Tracker detects and records boot sessions.
type Tracker struct {
	opts     Options
	log      *slog.Logger
	simulate chan simRequest

	mu sync.Mutex
	// early is the subscription Begin opens before submitting boot.start,
	// so track sees every step event; track takes it over.
	early *events.Subscription
}

func (t *Tracker) subscribe() *events.Subscription {
	return t.opts.Bus.Subscribe("boot", 1024, events.TypeFilter(core.EventUnitSyncChanged, core.EventUnitPhaseChanged,
		core.EventUnitHealthChanged, core.EventUnitSpecChanged, core.EventJobUpdated))
}

type simRequest struct {
	ctx   context.Context
	reply chan simReply
}

type simReply struct {
	session core.BootSession
	err     error
}

// New creates a tracker.
func New(opts Options) *Tracker {
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.SettleTimeout <= 0 {
		opts.SettleTimeout = 5 * time.Minute
	}
	if opts.StablePeriod < 0 {
		opts.StablePeriod = 0
	}
	return &Tracker{opts: opts, log: opts.Logger.With("component", "boot"), simulate: make(chan simRequest)}
}

// Detect returns the current boot session and whether it is new. On a new
// boot the persisted intents are cleared, so every unit starts from its
// spec's enabled value; on a manager restart within the same boot nothing
// is reset. Call it before the unit table is built.
func (t *Tracker) Detect(ctx context.Context) (core.BootSession, bool, error) {
	id, err := t.opts.BootID()
	if err != nil {
		return core.BootSession{}, false, err
	}
	existing, err := t.opts.Store.GetBoot(ctx, id)
	if err == nil {
		// A simulated boot (dev instances) that was still in progress when
		// the manager restarted is resumed instead of the kernel's session.
		if latest, lerr := t.opts.Store.LatestBoot(ctx); lerr == nil && latest != nil && latest.Simulated &&
			latest.SettledAt.IsZero() && latest.DetectedAt.After(existing.DetectedAt) {
			return *latest, false, nil
		}
		return *existing, false, nil
	}
	if !core.IsCode(err, core.CodeNotFound) {
		return core.BootSession{}, false, err
	}
	now := t.opts.Clock.Now()
	started := now
	if t.opts.BootTime != nil {
		if bt, err := t.opts.BootTime(); err == nil {
			started = bt
		}
	}
	b := core.BootSession{ID: id, StartedAt: started, DetectedAt: now}
	// SPEC-0013 A5: a failed write never stops the panel. Without the
	// cleared intents the caller ignores the stored ones on a new boot;
	// an unsaved session is detected as new again on the next start.
	if err := t.opts.Intents.ClearIntents(ctx); err != nil {
		t.log.Error("clear intents of the previous boot", "boot_id", id, "err", err)
	}
	if err := t.opts.Store.SaveBoot(ctx, b); err != nil {
		t.log.Error("save boot session", "boot_id", id, "err", err)
	}
	t.opts.Bus.Publish(core.Event{Type: core.EventBootStarted, Data: map[string]any{"boot_id": id, "started_at": started}})
	t.log.Info("new boot session", "boot_id", id, "booted_at", started)
	return b, true, nil
}

// Begin starts the units of an unsettled session: on a new boot every
// enabled unit, after a manager restart mid-boot the tracked units that
// are not up yet. It submits one boot.start job and records it in the
// session. Call it after the unit table is loaded and before the
// reconciler starts repairing, so the job owns the units first.
func (t *Tracker) Begin(ctx context.Context, session *core.BootSession, units *registry.Units, jobs Jobs) {
	if !session.SettledAt.IsZero() {
		return
	}
	tracked := map[core.UnitID]core.BootUnit{}
	for _, u := range session.Units {
		tracked[u.Unit] = u
	}
	fresh := len(session.Units) == 0 && len(session.JobIDs) == 0
	if fresh {
		for _, v := range units.List() {
			if v.Unit.Spec.Enabled {
				u := core.BootUnit{Unit: v.ID, Outcome: OutcomePending}
				tracked[v.ID] = u
				t.save(ctx, session.ID, u)
			}
		}
	}
	var targets []core.UnitID
	for id, u := range tracked {
		if u.Outcome != OutcomePending {
			continue
		}
		// A fresh session starts every enabled unit, as after a real boot
		// (a completed oneshot runs again; running units are skipped by
		// the plan). A resumed session only starts what is not up yet.
		// A resumed session also leaves alone units someone stopped by
		// hand after the boot began (their intent is now stopped).
		if v, ok := units.Get(id); ok && (fresh || (!up(v) && v.Status.Intent == core.IntentRunning)) {
			targets = append(targets, id)
		}
	}
	session.Units = sortedUnits(tracked)
	if len(targets) == 0 {
		return
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].String() < targets[j].String() })
	t.mu.Lock()
	if t.early == nil {
		t.early = t.subscribe()
	}
	t.mu.Unlock()
	pctx := core.WithPrincipal(ctx, core.SystemPrincipal("boot"))
	j, err := jobs.Submit(pctx, core.JobRequest{Action: core.ActionBootStart, Targets: targets, SkipSatisfied: true,
		Reason: "boot: start the enabled units", ReasonCode: core.ReasonBoot, ReasonParams: map[string]string{"session": session.ID}})
	if err != nil {
		t.log.Error("submit boot.start", "boot_id", session.ID, "err", err)
		return
	}
	session.JobIDs = append(session.JobIDs, j.ID)
	if err := t.opts.Store.SaveBoot(ctx, *session); err != nil {
		t.log.Error("save boot session", "err", err)
	}
	t.log.Info("boot.start submitted", "boot_id", session.ID, "job", j.ID, "units", len(targets))
}

// hasHealth: the unit has a health check, its own or the external
// system's (a container HEALTHCHECK reported by the provider).
func hasHealth(v registry.View) bool {
	return v.Unit.Spec.Health != nil || v.Status.Health != core.HealthDisabled
}

// up reports whether a unit looks up (used to decide which units a resumed
// session still has to start; readiness for the record is judged by
// readiness).
func up(v registry.View) bool {
	st := v.Status
	if st.Phase == core.PhaseExited && st.Completed {
		return true
	}
	return st.Phase == core.PhaseRunning && (st.Health == core.HealthHealthy || st.Health == core.HealthDisabled)
}

func sortedUnits(m map[core.UnitID]core.BootUnit) []core.BootUnit {
	out := make([]core.BootUnit, 0, len(m))
	for _, u := range m {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Unit.String() < out[j].Unit.String() })
	return out
}

// Serve tracks the current session until it settles, then serves
// simulated boots (dev instances) until ctx ends.
func (t *Tracker) Serve(ctx context.Context, session core.BootSession, units *registry.Units, jobs Jobs) {
	t.track(ctx, session, units, jobs)
	for {
		select {
		case <-ctx.Done():
			return
		case req := <-t.simulate:
			s, err := t.newSimulated(req.ctx, units, jobs)
			req.reply <- simReply{session: s, err: err}
			if err == nil {
				t.track(ctx, s, units, jobs)
			}
		}
	}
}

// Simulate starts a simulated boot: every running unit is stopped, a new
// session begins and its boot.start job is submitted. It fails with
// conflict while a session is in progress. Only dev instances expose it.
func (t *Tracker) Simulate(ctx context.Context) (core.BootSession, error) {
	req := simRequest{ctx: ctx, reply: make(chan simReply, 1)}
	select {
	case t.simulate <- req:
	case <-ctx.Done():
		return core.BootSession{}, ctx.Err()
	}
	select {
	case r := <-req.reply:
		return r.session, r.err
	case <-ctx.Done():
		return core.BootSession{}, ctx.Err()
	}
}

func (t *Tracker) newSimulated(ctx context.Context, units *registry.Units, jobs Jobs) (core.BootSession, error) {
	pctx := core.WithPrincipal(ctx, core.SystemPrincipal("dev-boot"))
	var running []core.UnitID
	for _, v := range units.List() {
		if ph := v.Status.Phase; ph != core.PhaseStopped && ph != core.PhaseExited && ph != core.PhaseFailed {
			running = append(running, v.ID)
		}
	}
	if len(running) > 0 {
		j, err := jobs.Submit(pctx, core.JobRequest{Action: core.ActionStop, Targets: running, SkipSatisfied: true, Reason: "simulated boot: stop everything first"})
		if err != nil {
			return core.BootSession{}, err
		}
		if err := waitJob(ctx, jobs, j.ID, 3*time.Minute); err != nil {
			return core.BootSession{}, err
		}
	}
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	now := t.opts.Clock.Now()
	s := core.BootSession{ID: "sim-" + hex.EncodeToString(rnd[:]), StartedAt: now, DetectedAt: now, Simulated: true}
	if err := t.opts.Store.SaveBoot(ctx, s); err != nil {
		return core.BootSession{}, err
	}
	t.opts.Bus.Publish(core.Event{Type: core.EventBootStarted, Data: map[string]any{"boot_id": s.ID, "started_at": now, "simulated": true}})
	t.log.Info("simulated boot session", "boot_id", s.ID)
	t.Begin(ctx, &s, units, jobs)
	return s, nil
}

func waitJob(ctx context.Context, jobs Jobs, id string, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		j, err := jobs.Get(ctx, id)
		if err == nil && j.State.Terminal() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return core.Errorf(core.CodeTimeout, "job %s did not finish", id)
}

// track records readiness of the session's units until all are ready or
// the settle timeout passes, then writes the summary. It returns at once
// for a settled session. Serve's simulate requests that arrive meanwhile
// are refused.
func (t *Tracker) track(ctx context.Context, session core.BootSession, units *registry.Units, jobs Jobs) {
	if !session.SettledAt.IsZero() {
		t.mu.Lock()
		if t.early != nil {
			t.early.Close()
			t.early = nil
		}
		t.mu.Unlock()
		return
	}
	t.mu.Lock()
	sub := t.early
	t.early = nil
	t.mu.Unlock()
	if sub == nil {
		sub = t.subscribe()
	}
	defer sub.Close()
	// Records are written even while the manager shuts down, so a
	// conclusion or a start time is never half-saved.
	sctx := context.WithoutCancel(ctx)

	byUnit := map[core.UnitID]core.BootUnit{}
	if s, err := t.opts.Store.GetBoot(ctx, session.ID); err == nil {
		session.Units = s.Units
		session.JobIDs = s.JobIDs
	}
	for _, u := range session.Units {
		byUnit[u.Unit] = u
	}
	ownJob := func(id string) bool {
		for _, j := range session.JobIDs {
			if j == id {
				return true
			}
		}
		return false
	}
	readyCount := func() int {
		n := 0
		for _, u := range byUnit {
			if u.Outcome == OutcomeReady {
				n++
			}
		}
		return n
	}
	update := func(u core.BootUnit) {
		byUnit[u.Unit] = u
		t.save(sctx, session.ID, u)
		t.opts.Bus.Publish(core.Event{Type: core.EventBootUpdated, Unit: u.Unit, Data: map[string]any{
			"boot_id": session.ID, "ready": readyCount(), "total": len(byUnit), "unit": u.Unit, "outcome": u.Outcome}})
	}
	pending := func() int {
		n := 0
		for _, u := range byUnit {
			if u.Outcome == OutcomePending {
				n++
			}
		}
		return n
	}
	// stepOf is the latest known state of each unit's boot.start step; a
	// unit with no entry is not part of any boot job.
	stepOf := map[core.UnitID]core.StepState{}
	recheck := make(chan core.UnitID, 256)
	var timers []core.Timer
	defer func() {
		for _, tm := range timers {
			tm.Stop()
		}
	}()
	// sinceOf is when this boot's start step for the unit began; zero when
	// no boot job started it. Readiness only counts state after it.
	sinceOf := func(id core.UnitID) time.Time {
		st, inJob := stepOf[id]
		if !inJob || st == core.StepSkipped {
			return time.Time{}
		}
		return byUnit[id].StartedAt
	}
	var fromJobs func()
	var check func(id core.UnitID)
	check = func(id core.UnitID) {
		u, tracked := byUnit[id]
		if !tracked || u.Outcome != OutcomePending {
			return
		}
		v, ok := units.Get(id)
		if !ok {
			return
		}
		st, inJob := stepOf[id]
		if inJob && st != core.StepSkipped && u.StartedAt.IsZero() {
			fromJobs() // the record knows more than the events seen so far
			u, st = byUnit[id], stepOf[id]
			if u.Outcome != OutcomePending {
				return
			}
		}
		if inJob && (st == core.StepPending || (st != core.StepSkipped && u.StartedAt.IsZero())) {
			return // this boot has not started it yet
		}
		ok, wait := readiness(v.Status, hasHealth(v), sinceOf(id), t.opts.Clock.Now(), t.opts.StablePeriod)
		if ok {
			u.Outcome, u.ReadyAt, u.ReasonCode, u.ReasonParams = OutcomeReady, t.opts.Clock.Now(), "", nil
			update(u)
			return
		}
		if wait > 0 {
			timers = append(timers, t.opts.Clock.AfterFunc(wait, func() {
				select {
				case recheck <- id:
				default:
				}
			}))
		}
	}
	// apply records what a boot.start step says about its unit. Start
	// times and skip codes are facts recorded whatever the outcome (a unit
	// may be seen ready before its step event arrives); reasons only
	// matter while the unit is not ready.
	apply := func(id core.UnitID, state core.StepState, errMsg, errCode string, errParams map[string]string, skipCode, dep string, at time.Time) {
		u, tracked := byUnit[id]
		if !tracked {
			return
		}
		if prev, seen := stepOf[id]; !seen || state != core.StepPending || prev == core.StepSkipped {
			stepOf[id] = state
		}
		changed := false
		switch state {
		case core.StepRunning, core.StepSucceeded, core.StepFailed:
			if u.StartedAt.IsZero() && !at.IsZero() {
				u.StartedAt, changed = at, true
			}
			if u.SkipCode != "" {
				u.SkipCode, changed = "", true
			}
			if state == core.StepFailed && u.Outcome == OutcomePending {
				u.ReasonCode, u.ReasonParams, changed = core.BootStartFailed, startFailedParams(errMsg, errCode, errParams), true
			}
		case core.StepSkipped:
			if u.StartedAt.IsZero() && u.SkipCode == "" && skipCode != "" {
				u.SkipCode, changed = skipCode, true
			}
			if skipCode == core.SkipDependencyFailed && u.Outcome == OutcomePending {
				u.ReasonCode, u.ReasonParams, changed = core.BootDependencyFailed, map[string]string{"unit": dep}, true
			}
		}
		if changed {
			update(u)
		}
	}
	// fromJobs applies the persisted step records of the session's jobs:
	// the engine persists every step change before announcing it, so the
	// record is complete whenever this runs, whatever events were missed.
	fromJobs = func() {
		for _, id := range session.JobIDs {
			j, err := jobs.Get(sctx, id)
			if err != nil {
				continue
			}
			for _, s := range j.Steps {
				apply(s.Unit, s.State, s.Error, s.ErrorCode, s.ErrorParams, s.SkipCode, s.SkipParams["unit"], s.StartedAt)
			}
		}
	}
	step := func(ev core.Event) {
		if !ownJob(ev.JobID) {
			return
		}
		raw, _ := ev.Data["step"].(map[string]any)
		if raw == nil {
			return
		}
		state, _ := raw["state"].(string)
		msg, _ := raw["error"].(string)
		code, _ := raw["skip_code"].(string)
		dep := ""
		if p, ok := raw["skip_params"].(map[string]string); ok {
			dep = p["unit"]
		}
		// The step's recorded start, never the time the event arrived: an
		// instance started right after the step must not look older.
		at, _ := raw["started_at"].(time.Time)
		errCode, _ := raw["error_code"].(string)
		errParams, _ := raw["error_params"].(map[string]string)
		apply(ev.Unit, core.StepState(state), msg, errCode, errParams, code, dep, at)
	}
	// finish waits briefly for the session's jobs to end, applies their
	// final records and marks tracked units no boot job started.
	finish := func() {
		deadline := time.Now().Add(10 * time.Second)
		for _, id := range session.JobIDs {
			for time.Now().Before(deadline) {
				if j, err := jobs.Get(sctx, id); err != nil || j.State.Terminal() {
					break
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(50 * time.Millisecond):
				}
			}
		}
		fromJobs()
		for _, u := range byUnit {
			if u.StartedAt.IsZero() && u.SkipCode == "" {
				u.SkipCode = core.BootNotInJob
				update(u)
			}
		}
	}
	fromJobs()
	for id := range byUnit {
		check(id)
	}
	remaining := t.opts.SettleTimeout - t.opts.Clock.Now().Sub(session.DetectedAt)
	if remaining < 0 {
		remaining = 0
	}
	timeout := time.NewTimer(remaining)
	defer timeout.Stop()
	for pending() > 0 {
		select {
		case <-ctx.Done():
			return
		case req := <-t.simulate:
			req.reply <- simReply{err: core.NewError(core.CodeConflict, "a boot session is still in progress").WithHint("wait until the current boot settles")}
		case ev := <-sub.C():
			if ev.Type == core.EventJobUpdated {
				step(ev)
			}
			check(ev.Unit)
		case id := <-recheck:
			check(id)
		case <-timeout.C:
			for id, u := range byUnit {
				if u.Outcome != OutcomePending {
					continue
				}
				u.Outcome = OutcomeFailed
				if u.ReasonCode == "" {
					u.ReasonCode = core.BootNotReady
					if v, ok := units.Get(id); ok {
						u.ReasonCode, u.ReasonParams = notReadyReason(v.Status, hasHealth(v), sinceOf(id))
					}
				}
				update(u)
			}
		}
	}
	// The session settles now; finish only completes the records.
	session.SettledAt = t.opts.Clock.Now()
	sum := core.BootSummary{Total: len(byUnit), DurationSeconds: session.SettledAt.Sub(session.StartedAt).Seconds()}
	for _, u := range byUnit {
		if u.Outcome == OutcomeReady {
			sum.Ready++
		} else {
			sum.NotReady++
		}
	}
	session.Summary = &sum
	// The conclusion is saved first; finish then only completes start
	// times and skip codes from the job records.
	if err := t.opts.Store.SaveBoot(sctx, session); err != nil {
		t.log.Error("save boot session", "err", err)
		return
	}
	finish()
	t.opts.Bus.Publish(core.Event{Type: core.EventBootSettled, Data: map[string]any{
		"boot_id": session.ID, "total": sum.Total, "ready": sum.Ready, "not_ready": sum.NotReady, "failed": sum.NotReady,
		"duration_seconds": sum.DurationSeconds,
	}})
	t.log.Info("boot session settled", "boot_id", session.ID, "ready", sum.Ready, "not_ready", sum.NotReady)
}

func (t *Tracker) save(ctx context.Context, bootID string, u core.BootUnit) {
	if err := t.opts.Store.SaveBootUnit(ctx, bootID, u); err != nil {
		t.log.Error("save boot unit", "unit", u.Unit, "err", err)
	}
}

// startFailedParams are the params of a boot unit's start_failed reason:
// the step's own start_failed reason when it has one (cause, path,
// detail), otherwise cause "other" with the step error as detail.
func startFailedParams(errMsg, code string, params map[string]string) map[string]string {
	out := map[string]string{"cause": core.StartCauseOther, "detail": errMsg}
	if code == core.ReasonStartFailed {
		for k, v := range params {
			out[k] = v
		}
	}
	return out
}
