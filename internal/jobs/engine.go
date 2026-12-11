// Package jobs implements the job engine: every change (start, stop,
// restart, and from WP2 on spec changes) is a job that is planned in
// dependency order, authorized by the policy layer, executed with at most
// one active job per unit, persisted and audited.
package jobs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Aimang2002/elysian/internal/bounded"
	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/events"
	"github.com/Aimang2002/elysian/internal/registry"
)

// Store is what the engine persists to.
type Store interface {
	core.JobStore
	core.AuditLog
}

// StepFunc executes one plan step for one unit. It runs with the step
// timeout in ctx and the principal of the job in ctx.
type StepFunc func(ctx context.Context, unit registry.View, step core.PlanStep) error

// ObjectStepFunc executes one step of a discovered.* job: one object (and
// for adopt, the unit spec to write). A *core.StepError gives the failure
// a stable code.
type ObjectStepFunc func(ctx context.Context, item core.JobItem) error

// Options configures the engine.
type Options struct {
	Units     *registry.Units
	Providers *core.Registry[core.Provider]
	Policy    core.Policy
	Store     Store
	// Specs enables the unit.apply and unit.delete actions.
	Specs  core.SpecStore
	Bus    *events.Bus
	Clock  core.Clock
	Logger *slog.Logger
	// StepTimeout bounds one step (default 2m).
	StepTimeout time.Duration
	// IdempotencyTTL is how long keys are remembered (default 24h).
	IdempotencyTTL time.Duration
	// HealthyWaitTimeout bounds waiting for a dependency condition.
	HealthyWaitTimeout time.Duration
	// AccessRecovery bounds how long an access path restart waits for the
	// unit to recover before it starts it once more (default 30s).
	AccessRecovery time.Duration
	// RecoveryPoll is how often recovery is checked (default 250ms;
	// tests shorten it).
	RecoveryPoll time.Duration
	// Approvals stores approval tickets (SPEC-0007 3.2). Without it a
	// require_approval decision only records the job as pending_approval.
	Approvals core.ApprovalStore
	// ApprovalExpiry is a ticket's lifetime (default 30m, 5m to 24h);
	// NightApprovalExpiry the lifetime of one created in the quiet hours
	// (default 8h, and at least until the quiet hours end plus
	// ApprovalExpiry, so the morning summary can still be acted on).
	ApprovalExpiry      time.Duration
	NightApprovalExpiry time.Duration
	// Quiet reports whether t is in the notification quiet hours and when
	// they end (nil: never quiet).
	Quiet func(t time.Time) (end time.Time, in bool)
	// Paused reports whether the automation switch is paused: no ticket
	// can be approved then (nil: never).
	Paused func() bool
	// ApprovalSweep is how often expired tickets are looked for (default
	// 15s).
	ApprovalSweep time.Duration
	// Principals finds a ticket's requester as it is now when the ticket
	// is approved (SPEC-0014 2.2); nil: the snapshot taken when it asked
	// is used.
	Principals core.PrincipalResolver
}

// Engine is the job engine. It implements core.JobSubmitter.
type Engine struct {
	opts Options
	log  *slog.Logger

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu        sync.Mutex
	active    map[core.UnitID]string
	executors map[core.Action]StepFunc
	objects   map[core.Action]ObjectStepFunc
	closed    bool
	// plans are the dry runs' plan ids (require_plan), in memory: they
	// live PlanTTL, at most maxPlans of them (SPEC-0013 A4).
	plans *bounded.Map[string, planRecord]
	// plansWarned is when a full plan table was last logged.
	plansWarned time.Time
	// deciding serializes approval decisions.
	deciding sync.Mutex
}

var _ core.JobSubmitter = (*Engine)(nil)

// New creates an engine with the built-in start, stop and restart
// executors.
func New(opts Options) *Engine {
	if opts.AccessRecovery <= 0 {
		opts.AccessRecovery = 30 * time.Second
	}
	if opts.RecoveryPoll <= 0 {
		opts.RecoveryPoll = 250 * time.Millisecond
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.StepTimeout <= 0 {
		opts.StepTimeout = 2 * time.Minute
	}
	if opts.IdempotencyTTL <= 0 {
		opts.IdempotencyTTL = 24 * time.Hour
	}
	if opts.HealthyWaitTimeout <= 0 {
		opts.HealthyWaitTimeout = 2 * time.Minute
	}
	if opts.ApprovalExpiry <= 0 {
		opts.ApprovalExpiry = core.DefaultApprovalExpiry
	}
	if opts.NightApprovalExpiry <= 0 {
		opts.NightApprovalExpiry = core.DefaultNightApprovalExpiry
	}
	if opts.ApprovalSweep <= 0 {
		opts.ApprovalSweep = 15 * time.Second
	}
	ctx, cancel := context.WithCancel(context.Background())
	e := &Engine{opts: opts, log: opts.Logger.With("component", "jobs"), ctx: ctx, cancel: cancel,
		active: map[core.UnitID]string{}, executors: map[core.Action]StepFunc{}, objects: map[core.Action]ObjectStepFunc{},
		plans: bounded.New[string, planRecord](maxPlans)}
	e.executors[core.ActionStart] = e.execStart
	e.executors[core.ActionStop] = e.execStop
	e.executors[core.ActionRestart] = e.execRestart
	e.executors[core.ActionBootStart] = e.execStart
	if opts.Specs != nil {
		e.executors[core.ActionApply] = e.execApply
		e.executors[core.ActionDelete] = e.execDelete
		e.executors[core.ActionEnable] = e.execSetBoot(true)
		e.executors[core.ActionDisable] = e.execSetBoot(false)
		e.executors[core.ActionBootPush] = e.execBootPush
		e.executors[core.ActionBootPull] = e.execBootPull
	}
	return e
}

// RegisterObjectExecutor adds the executor of a discovered.* action.
func (e *Engine) RegisterObjectExecutor(a core.Action, f ObjectStepFunc) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !core.ObjectAction(a) {
		return core.Errorf(core.CodeInvalidArgument, "%s is not an object action", a)
	}
	if _, ok := e.objects[a]; ok {
		return core.Errorf(core.CodeAlreadyExists, "executor for %s already registered", a)
	}
	e.objects[a] = f
	return nil
}

// RegisterExecutor adds the executor of a new action (for example spec
// apply and delete in WP2). Registering an existing action fails.
func (e *Engine) RegisterExecutor(a core.Action, f StepFunc) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.executors[a]; ok {
		return core.Errorf(core.CodeAlreadyExists, "executor for %s already registered", a)
	}
	e.executors[a] = f
	return nil
}

// Recover marks jobs that were queued or running when the manager stopped
// as failed. Call once at startup before submitting.
func (e *Engine) Recover(ctx context.Context) error {
	jobs, err := e.opts.Store.ListJobs(ctx, core.JobQuery{States: []core.JobState{core.JobQueued, core.JobRunning}, Limit: 1000})
	if err != nil {
		return err
	}
	for _, j := range jobs {
		j.State = core.JobFailed
		j.FinishedAt = e.opts.Clock.Now()
		j.Error = core.NewError(core.CodeUnavailable, "interrupted by a manager restart").WithHint("check the unit state and resubmit if needed")
		for i := range j.Steps {
			if j.Steps[i].State == core.StepPending || j.Steps[i].State == core.StepRunning {
				j.Steps[i].State = core.StepSkipped
				j.Steps[i].SkipCode = core.SkipInterrupted
			}
		}
		if err := e.opts.Store.SaveJob(ctx, j); err != nil {
			// SPEC-0013 A5: a failed write never stops the panel; the
			// job stays as it was and is marked again on the next start.
			e.log.Error("mark interrupted job", "job", j.ID, "err", err)
			continue
		}
		e.log.Warn("job interrupted by manager restart", "job", j.ID)
	}
	return nil
}

// Get returns a job.
func (e *Engine) Get(ctx context.Context, id string) (*core.Job, error) {
	return e.opts.Store.GetJob(ctx, id)
}

// List lists jobs.
func (e *Engine) List(ctx context.Context, q core.JobQuery) ([]*core.Job, error) {
	return e.opts.Store.ListJobs(ctx, q)
}

// ActiveJob returns the id of the job currently holding a unit.
func (e *Engine) ActiveJob(id core.UnitID) (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	j, ok := e.active[id]
	return j, ok
}

func newID() string {
	var b [10]byte
	_, _ = rand.Read(b[:])
	return "j_" + hex.EncodeToString(b[:])
}

func requestHash(req core.JobRequest) string {
	ids := make([]string, len(req.Targets))
	for i, t := range req.Targets {
		ids[i] = t.String()
	}
	sort.Strings(ids)
	extra := ""
	if req.Spec != nil {
		b, _ := json.Marshal(req.Spec)
		extra += "\n" + string(b)
	}
	if req.SetEnabled != nil {
		extra += fmt.Sprintf("\nenabled=%v", *req.SetEnabled)
	}
	if req.RestartAfter {
		extra += "\nrestart"
	}
	if req.WithDependencies {
		extra += "\nwith_dependencies"
	}
	if req.WithDependents {
		extra += "\nwith_dependents"
	}
	if len(req.Items) > 0 {
		b, _ := json.Marshal(req.Items)
		extra += "\n" + string(b)
	}
	sum := sha256.Sum256([]byte(string(req.Action) + "\n" + strings.Join(ids, ",") + extra))
	return hex.EncodeToString(sum[:])
}

// Submit implements core.JobSubmitter.
func (e *Engine) Submit(ctx context.Context, req core.JobRequest) (*core.Job, error) {
	principal, ok := core.PrincipalFrom(ctx)
	if !ok {
		return nil, core.NewError(core.CodeUnauthenticated, "no principal in request context")
	}
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return nil, core.NewError(core.CodeUnavailable, "job engine is shutting down")
	}
	pr, err := e.prepare(ctx, principal, req)
	if err != nil {
		return nil, err
	}
	return e.decide(ctx, principal, pr.req, pr)
}

// prepared is a request planned but not yet decided: the job with its
// plan and steps, and what the policy needs to see.
type prepared struct {
	req      core.JobRequest
	job      *core.Job
	ptargets []core.PolicyTarget
	risk     core.Risk
	closes   bool
	// frozen lists the access path fields an apply changes (SPEC-0013 B3);
	// deferred is a refusal that applies only if the policy allows.
	frozen   []string
	deferred error
	// effects are the further actions the request has the effect of
	// (sideEffects); the policy is asked for their permissions too.
	effects []core.Action
	// views and added are set for unit actions (not discovered.*).
	views map[string]registry.View
	added map[string]string
}

// prepare validates and plans a request for principal; it does not ask
// the policy. Approving a ticket prepares its request again to compare
// the plans.
func (e *Engine) prepare(ctx context.Context, principal core.Principal, req core.JobRequest) (*prepared, error) {
	var deferred error
	e.mu.Lock()
	_, known := e.executors[req.Action]
	if !known {
		_, known = e.objects[req.Action]
	}
	e.mu.Unlock()
	if !known {
		return nil, core.Errorf(core.CodeInvalidArgument, "unknown action %q", req.Action)
	}
	if core.ObjectAction(req.Action) {
		return e.prepareObjects(ctx, principal, req)
	}
	if len(req.Items) > 0 {
		return nil, core.NewError(core.CodeInvalidArgument, "items are only valid for discovered.* actions")
	}
	if req.Spec != nil && req.Action != core.ActionApply {
		return nil, core.NewError(core.CodeInvalidArgument, "a spec payload is only valid for unit.apply")
	}
	if req.InitialIntent != "" && req.Action != core.ActionApply {
		return nil, core.NewError(core.CodeInvalidArgument, "initial_intent is only valid for unit.apply")
	}
	if req.Action == core.ActionApply {
		if req.Spec == nil {
			return nil, core.NewError(core.CodeInvalidArgument, "unit.apply needs a spec")
		}
		id := req.Spec.ID(e.opts.Units.Node())
		for _, t := range req.Targets {
			if t != id {
				return nil, core.Errorf(core.CodeInvalidArgument, "target %s does not match the spec (%s)", t, id)
			}
		}
		req = e.normalize(req)
		if err := e.checkExec(ctx, principal, req.Spec); err != nil {
			return nil, err
		}
		if err := e.checkImmutable(ctx, *req.Spec); err != nil {
			if len(e.accessPathChanges(ctx, *req.Spec)) == 0 {
				return nil, err
			}
			// SPEC-0013 B3: on an access path unit the deployment's level
			// answers first (403 access_path_locked); the field stays
			// immutable for whoever the level lets through.
			deferred = err
		}
		if err := e.opts.Specs.Check(ctx, *req.Spec); err != nil {
			return nil, err
		}
	}
	if req.SetEnabled != nil && req.Action != core.ActionStart && req.Action != core.ActionStop {
		return nil, core.NewError(core.CodeInvalidArgument, "set_enabled is only valid for start and stop")
	}
	if req.WithDependencies && req.Action != core.ActionStart {
		return nil, core.NewError(core.CodeInvalidArgument, "with_dependencies is only valid for start")
	}
	if req.WithDependents && req.Action != core.ActionStop {
		return nil, core.NewError(core.CodeInvalidArgument, "with_dependents is only valid for stop")
	}
	if req.RestartAfter && req.Action != core.ActionApply {
		return nil, core.NewError(core.CodeInvalidArgument, "restart_after is only valid for unit.apply")
	}
	if req.RestoreIn.D() > 0 && req.Action != core.ActionStop {
		return nil, core.NewError(core.CodeInvalidArgument, "restore_in is only valid for stop")
	}
	if req.Action == core.ActionApply {
		if err := e.checkAccessPathAdmin(ctx, principal, req.Spec); err != nil {
			return nil, err
		}
	}
	if req.Action == core.ActionDelete {
		for _, t := range req.Targets {
			if err := e.opts.Specs.CheckDelete(ctx, t.Name); err != nil {
				return nil, err
			}
		}
	}
	if len(req.Targets) == 0 {
		return nil, core.NewError(core.CodeInvalidArgument, "no targets")
	}
	views := make(map[string]registry.View, len(req.Targets))
	targets := make([]core.UnitID, 0, len(req.Targets))
	for _, id := range req.Targets {
		if req.Action == core.ActionApply {
			v, ok := e.opts.Units.Get(id)
			if !ok {
				v = registry.View{ID: id}
			}
			v.Unit = *req.Spec
			views[id.Name] = v
			targets = append(targets, id)
			continue
		}
		v, err := e.opts.Units.Lookup(id)
		if err != nil {
			return nil, err
		}
		if _, dup := views[v.ID.Name]; dup {
			continue
		}
		views[v.ID.Name] = v
		targets = append(targets, v.ID)
	}
	if !req.SkipSatisfied && req.Action != core.ActionApply {
		if err := e.checkCapabilities(req.Action, views); err != nil {
			return nil, err
		}
	}
	// Across the request's scope (SPEC-0005 3.2): dependencies that are
	// not running (start) and running dependents (stop) are brought along
	// when asked, otherwise reported as warnings.
	added := map[string]string{}
	var warnings []core.PlanWarning
	if req.Action == core.ActionStart || req.Action == core.ActionStop {
		extra, w := Expand(e.opts.Units.List(), req.Action, views, req.WithDependencies, req.WithDependents)
		warnings = w
		why := core.AddedDependency
		if req.Action == core.ActionStop {
			why = core.AddedDependent
		}
		names := make([]string, 0, len(extra))
		for n := range extra {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			views[n] = extra[n]
			targets = append(targets, extra[n].ID)
			added[n] = why
		}
	}
	planAction := req.Action
	if planAction == core.ActionBootStart {
		planAction = core.ActionStart
	}
	plan, err := e.plan(planAction, views)
	if err != nil {
		return nil, err
	}
	plan.Warnings = warnings
	for li := range plan.Layers {
		for si := range plan.Layers[li] {
			plan.Layers[li][si].Added = added[plan.Layers[li][si].Unit.Name]
		}
	}
	ptargets := make([]core.PolicyTarget, 0, len(targets))
	for _, id := range targets {
		ptargets = append(ptargets, e.policyTarget(req.Action, id, views[id.Name]))
	}
	risk := core.ActionRisk(req.Action, len(targets))
	if req.SetEnabled != nil && risk < core.RiskR2 {
		// Changing start-on-boot is R2; the combined job takes the higher level.
		risk = core.RiskR2
	}
	// ADR-0013: stop, disable and delete close an access path; an apply
	// that drops the attribute does too (a restart never does), and so
	// does one that changes what the unit manages or whether it starts on
	// boot (SPEC-0013 B3).
	closes := core.ClosesAccessPath(req.Action, applyAccessPath(req, views, targets))
	var frozen []string
	if req.Action == core.ActionApply && req.Spec != nil {
		frozen = e.accessPathChanges(ctx, *req.Spec)
	}
	if len(frozen) > 0 {
		closes = true
	}

	job := &core.Job{
		ID: newID(), Action: req.Action, Targets: targets, Principal: principal, Reason: req.Reason,
		ReasonCode: req.ReasonCode, ReasonParams: req.ReasonParams,
		DryRun: req.DryRun, IdempotencyKey: req.IdempotencyKey, RequestID: req.RequestID,
		Plan: plan, CreatedAt: e.opts.Clock.Now(), Spec: req.Spec,
		RestartAfter: req.RestartAfter, SetEnabled: req.SetEnabled, InitialIntent: req.InitialIntent,
		WithDependencies: req.WithDependencies, WithDependents: req.WithDependents, RestoreIn: req.RestoreIn,
	}
	if req.Action == core.ActionApply || req.Action == core.ActionDelete {
		if before, err := e.opts.Specs.Get(ctx, targets[0].Name); err == nil {
			job.SpecBefore = &before
		}
	}
	for li, layer := range plan.Layers {
		for _, s := range layer {
			step := core.JobStep{Unit: s.Unit, Action: s.Action, Layer: li, State: core.StepPending}
			if req.SkipSatisfied {
				if v, ok := views[s.Unit.Name]; ok && v.Unit.Spec.AccessPath && req.Action != core.ActionBootStart {
					// ADR-0013: batch and group operations leave the access
					// path alone; it is only operated on its own page.
					step.State, step.SkipCode = core.StepSkipped, core.SkipAccessPath
				} else if code, params := satisfied(s.Action, views[s.Unit.Name]); code != "" {
					step.State, step.SkipCode, step.SkipParams = core.StepSkipped, code, params
				}
			}
			job.Steps = append(job.Steps, step)
		}
	}
	pr := &prepared{req: req, job: job, ptargets: ptargets, risk: risk, closes: closes, frozen: frozen, deferred: deferred,
		views: views, added: added, effects: e.sideEffects(req, job.SpecBefore, views)}
	job.Plan.Hash = e.planHash(pr)
	return pr, nil
}

// decide asks the policy about a prepared request and finishes the
// submission: require_plan's plan_id is checked against the plan's hash,
// a dry run gets a plan id, and the job is enqueued (or recorded as
// rejected or waiting for approval).
func (e *Engine) decide(ctx context.Context, principal core.Principal, req core.JobRequest, pr *prepared) (*core.Job, error) {
	job := pr.job
	job.PlanID = req.PlanID
	planStatus := e.checkPlan(principal, req.PlanID, job.Plan.Hash)
	decision, extra, err := e.decideAll(ctx, core.PolicyRequest{Principal: principal, Action: req.Action,
		Risk: pr.risk, Targets: pr.ptargets, Reason: req.Reason, DryRun: req.DryRun,
		ClosesAccessPath: pr.closes, Source: core.SourceFrom(ctx), Plan: planStatus}, core.RequestPermissions(req, pr.effects...))
	if err != nil {
		// Fail closed.
		decision = core.Decision{Effect: core.EffectDeny, Reason: "policy error: " + err.Error(), Policy: e.opts.Policy.Name(), Risk: pr.risk}
	}
	if decision.Effect == core.EffectDeny && !extra && len(pr.added) > 0 {
		decision = e.blameAdded(ctx, principal, req, pr.risk, pr.views, pr.added, decision)
	}
	job.Decision = &decision
	job.Plan.Risk = decision.Risk
	job.Plan.RequiresApproval = decision.Effect == core.EffectRequireApproval
	// The preflight looks at the file system; only principals allowed to
	// make the change may see its answers.
	if decision.Effect == core.EffectAllow && pr.views != nil {
		job.Preflight = e.preflight(ctx, req, job, pr.views)
	}
	if pr.deferred != nil && decision.Effect != core.EffectDeny {
		return nil, pr.deferred
	}
	if req.DryRun && decision.Effect != core.EffectDeny {
		job.Plan.ID = e.rememberPlan(principal, job.Plan.Hash)
	}
	out, err := e.enqueue(ctx, req, job, principal)
	if err != nil && len(pr.frozen) > 0 && job.Error != nil && job.Error.Code == core.CodeForbidden {
		// Which fields of the access path the edit would change
		// (SPEC-0013 B3).
		return out, job.Error.WithDetail("fields", pr.frozen).
			WithHint("these fields of an access path unit can only be changed on the machine itself")
	}
	return out, err
}

// sideEffects are the further actions a unit request has the effect of in
// the current state (SPEC-0014 supplement): an apply that changes
// spec.enabled enables or disables (a new unit counts as not enabled);
// one after which the reconciler starts the unit at once (a new enabled
// unit with auto repair, or auto repair turned on for a unit that should
// run but is stopped) starts; a delete of an active unit its provider
// stops first stops. Adoption (initial_intent) keeps the object's state
// and has none.
func (e *Engine) sideEffects(req core.JobRequest, before *core.Unit, views map[string]registry.View) []core.Action {
	var out []core.Action
	switch req.Action {
	case core.ActionApply:
		if req.InitialIntent != "" {
			return nil
		}
		u := *req.Spec
		if was := before != nil && before.Spec.Enabled; u.Spec.Enabled && !was {
			out = append(out, core.ActionEnable)
		} else if !u.Spec.Enabled && was {
			out = append(out, core.ActionDisable)
		}
		v := views[u.Metadata.Name]
		created := before == nil && u.Spec.Enabled
		repaired := before != nil && !v.AutoRepair && v.Status.Intent == core.IntentRunning && v.Status.Phase == core.PhaseStopped
		if (created || repaired) && e.autoRepair(u) {
			out = append(out, core.ActionStart)
		}
	case core.ActionDelete:
		for _, v := range views {
			if v.DeleteStops && v.Status.Phase.Active() {
				return []core.Action{core.ActionStop}
			}
		}
	}
	return out
}

// autoRepair is u's spec.auto_repair with its provider's default applied.
func (e *Engine) autoRepair(u core.Unit) bool {
	if u.Spec.AutoRepair != nil {
		return *u.Spec.AutoRepair
	}
	if p, ok := e.opts.Providers.Get(u.Spec.Provider); ok {
		if d, ok := p.(core.Defaulter); ok {
			return d.Defaults().AutoRepair
		}
	}
	return false
}

// decideAll asks the policy once per permission a request needs
// (core.RequestPermissions, SPEC-0014 2.3) and combines the answers: the
// first refusal refuses the whole request (extra reports that it was one
// of the further permissions of a combined request); otherwise approval
// is needed when any answer asks for it. The statements and the budget
// charges are the union, each statement charged once per unit.
func (e *Engine) decideAll(ctx context.Context, req core.PolicyRequest, perms []core.Permission) (core.Decision, bool, error) {
	var out core.Decision
	for i, perm := range perms {
		req.Permission = perm
		d, err := e.opts.Policy.Decide(ctx, req)
		if err != nil {
			return d, i > 0, err
		}
		if d.Effect == core.EffectDeny {
			if i > 0 {
				d.Reason = fmt.Sprintf("%s combined with this request also needs %s: %s", req.Action, perm, d.Reason)
			}
			return d, i > 0, nil
		}
		if i == 0 {
			out = d
			continue
		}
		if d.Effect == core.EffectRequireApproval && out.Effect != core.EffectRequireApproval {
			out.Effect, out.Reason = d.Effect, d.Reason
		}
		out.Risk = max(out.Risk, d.Risk)
		for _, st := range d.Statements {
			if !slices.Contains(out.Statements, st) {
				out.Statements = append(out.Statements, st)
			}
		}
		slices.Sort(out.Statements)
		for _, u := range d.Usage {
			j := slices.IndexFunc(out.Usage, func(x core.StatementUse) bool { return x.Key == u.Key })
			if j < 0 {
				out.Usage = append(out.Usage, u)
				continue
			}
			for _, id := range u.Units {
				if !slices.Contains(out.Usage[j].Units, id) {
					out.Usage[j].Units = append(out.Usage[j].Units, id)
				}
			}
		}
	}
	return out, false, nil
}

// enqueue finishes a submission: dry runs return the plan; otherwise the
// idempotency key is reserved, the policy decision applied, the units (or
// objects) locked and the job started.
func (e *Engine) enqueue(ctx context.Context, req core.JobRequest, job *core.Job, principal core.Principal) (*core.Job, error) {
	if req.DryRun {
		job.State = core.JobPlanned
		return job, nil
	}

	if req.IdempotencyKey != "" {
		existing, created, err := e.opts.Store.ReserveIdempotencyKey(ctx, core.IdempotencyRecord{
			PrincipalID: principal.String(), Key: req.IdempotencyKey, RequestHash: requestHash(req),
			JobID: job.ID, ExpiresAt: e.opts.Clock.Now().Add(e.opts.IdempotencyTTL),
		})
		if err != nil {
			return nil, err
		}
		if !created {
			if existing.RequestHash != requestHash(req) {
				return nil, core.NewError(core.CodeIdempotencyMismatch, "idempotency key was used for a different request").
					WithHint("use a new key for a different request").WithDetail("job_id", existing.JobID)
			}
			return e.waitForJob(ctx, existing.JobID)
		}
	}

	decision := *job.Decision
	switch decision.Effect {
	case core.EffectDeny:
		job.State = core.JobRejected
		job.FinishedAt = job.CreatedAt
		code := core.CodePolicyDenied
		switch decision.ReasonCode {
		case core.ReasonAccessPathLocked, core.ReasonAccessPathNeedsPermission:
			// Closing an access path unit is refused by the deployment's
			// level: forbidden with the reason code, as ADR-0013 says.
			code = core.CodeForbidden
		case core.ReasonForbiddenZone:
			code = core.CodeForbiddenZone
		}
		job.Error = core.Errorf(code, "denied by policy %s: %s", decision.Policy, decision.Reason).
			WithDetail("reason_code", decision.ReasonCode)
		e.persist(job)
		e.audit(job, "rejected")
		return job, job.Error
	case core.EffectRequireApproval:
		return e.requestApproval(ctx, req, job, principal)
	}

	if busy := e.acquire(job.ID, lockIDs(job)); busy != nil {
		if req.IdempotencyKey != "" {
			_ = e.opts.Store.ReleaseIdempotencyKey(context.WithoutCancel(ctx), principal.String(), req.IdempotencyKey)
		}
		return nil, busy
	}
	job.State = core.JobQueued
	if err := e.opts.Store.SaveJob(ctx, job); err != nil {
		e.release(job.ID, lockIDs(job))
		if req.IdempotencyKey != "" {
			_ = e.opts.Store.ReleaseIdempotencyKey(context.WithoutCancel(ctx), principal.String(), req.IdempotencyKey)
		}
		return nil, err
	}
	e.recordUsage(ctx, principal, decision)
	e.audit(job, "queued")
	snapshot := cloneJob(job)
	e.wg.Add(1)
	go e.run(job)
	return snapshot, nil
}

// recordUsage charges an executed (or submitted for approval) change to
// the budgets and cooldowns of the statements that allowed it.
func (e *Engine) recordUsage(ctx context.Context, principal core.Principal, d core.Decision) {
	rec, ok := e.opts.Policy.(core.UsageRecorder)
	if !ok || len(d.Usage) == 0 {
		return
	}
	if err := rec.RecordUsage(context.WithoutCancel(ctx), principal, d); err != nil {
		e.log.Error("record policy usage", "principal", principal.String(), "err", err)
	}
}

// normalize applies the defaults Submit applies before hashing a request
// (apply: apiVersion, kind and the target derived from the spec).
func (e *Engine) normalize(req core.JobRequest) core.JobRequest {
	if req.Action != core.ActionApply || req.Spec == nil {
		return req
	}
	spec := *req.Spec
	if spec.APIVersion == "" {
		spec.APIVersion = core.APIVersion
	}
	if spec.Kind == "" {
		spec.Kind = core.KindUnit
	}
	req.Spec = &spec
	req.Targets = []core.UnitID{spec.ID(e.opts.Units.Node())}
	return req
}

// Replay answers a request whose Idempotency-Key was already used by the
// same principal, before any other check (the API contract: the same key
// and request give the first response). found is false when the key is
// new; a key used for a different request is idempotency_key_reused.
func (e *Engine) Replay(ctx context.Context, req core.JobRequest) (job *core.Job, found bool, err error) {
	if req.IdempotencyKey == "" || req.DryRun {
		return nil, false, nil
	}
	principal, ok := core.PrincipalFrom(ctx)
	if !ok {
		return nil, false, nil
	}
	rec, found, err := e.opts.Store.LookupIdempotencyKey(ctx, principal.String(), req.IdempotencyKey)
	if err != nil || !found {
		return nil, false, err
	}
	if rec.RequestHash != requestHash(e.normalize(req)) {
		return nil, true, core.NewError(core.CodeIdempotencyMismatch, "idempotency key was used for a different request").
			WithHint("use a new key for a different request").WithDetail("job_id", rec.JobID)
	}
	j, err := e.waitForJob(ctx, rec.JobID)
	return j, true, err
}

// prepareObjects plans a discovered.* job: one step per object, one layer
// (steps are independent; a failure does not stop the others).
func (e *Engine) prepareObjects(ctx context.Context, principal core.Principal, req core.JobRequest) (*prepared, error) {
	if len(req.Targets) > 0 || req.Spec != nil || req.SetEnabled != nil || req.RestartAfter {
		return nil, core.Errorf(core.CodeInvalidArgument, "%s takes items only", req.Action)
	}
	if len(req.Items) == 0 {
		return nil, core.NewError(core.CodeInvalidArgument, "no items")
	}
	seen := map[core.ObjectRef]bool{}
	targets := []core.UnitID{}
	var ptargets []core.PolicyTarget
	job := &core.Job{
		ID: newID(), Action: req.Action, Principal: principal, Reason: req.Reason,
		DryRun: req.DryRun, IdempotencyKey: req.IdempotencyKey, RequestID: req.RequestID, CreatedAt: e.opts.Clock.Now(),
	}
	var layer []core.PlanStep
	for _, it := range req.Items {
		if it.Object.Provider == "" || it.Object.Name == "" {
			return nil, core.NewError(core.CodeInvalidArgument, "every item needs a provider and a name")
		}
		if seen[it.Object] {
			return nil, core.Errorf(core.CodeInvalidArgument, "%s is listed twice", it.Object)
		}
		seen[it.Object] = true
		if req.Action == core.ActionAdopt {
			if it.Spec == nil {
				return nil, core.Errorf(core.CodeInvalidArgument, "adopting %s needs a spec", it.Object)
			}
			spec := *it.Spec
			if spec.APIVersion == "" {
				spec.APIVersion = core.APIVersion
			}
			if spec.Kind == "" {
				spec.Kind = core.KindUnit
			}
			it.Spec = &spec
			// Adopting writes a new unit: it may not bring execution
			// fields a person did not define (SPEC-0012 3.1).
			if err := e.checkExecFields(ctx, principal, nil, spec); err != nil {
				return nil, err
			}
			if id, err := core.NewUnitID(e.opts.Units.Node(), spec.Spec.Provider, spec.Metadata.Name); err == nil {
				targets = append(targets, id)
				ptargets = append(ptargets, core.PolicyTarget{ID: id, Protected: spec.Spec.Protected || spec.Spec.AccessPath, AccessPath: spec.Spec.AccessPath, Group: spec.Metadata.Group, Tags: spec.Metadata.Tags})
			}
		} else {
			it.Spec = nil
		}
		obj := it.Object
		layer = append(layer, core.PlanStep{Object: &obj, Action: req.Action})
		job.Objects = append(job.Objects, obj)
		job.Steps = append(job.Steps, core.JobStep{Object: &obj, Spec: it.Spec, Action: req.Action, State: core.StepPending})
	}
	job.Targets = targets
	job.Plan = &core.Plan{Layers: [][]core.PlanStep{layer}}
	pr := &prepared{req: req, job: job, ptargets: ptargets, risk: core.ActionRisk(req.Action, len(req.Items))}
	job.Plan.Hash = e.planHash(pr)
	return pr, nil
}

// lockIDs are the keys a job holds while it runs: its units, and for
// object steps a key per object (never a real unit id: the name carries a
// prefix units cannot have).
func lockIDs(j *core.Job) []core.UnitID {
	ids := append([]core.UnitID(nil), j.Targets...)
	for _, o := range j.Objects {
		ids = append(ids, core.UnitID{Provider: o.Provider, Name: "object:" + o.Name})
	}
	return ids
}

// waitForJob returns the job of an idempotent resubmission; the original
// submission may still be saving it.
func (e *Engine) waitForJob(ctx context.Context, id string) (*core.Job, error) {
	deadline := time.Now().Add(2 * time.Second)
	for {
		j, err := e.opts.Store.GetJob(ctx, id)
		if err == nil || !core.IsCode(err, core.CodeNotFound) || time.Now().After(deadline) {
			return j, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (e *Engine) acquire(jobID string, ids []core.UnitID) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, id := range ids {
		if other, busy := e.active[id]; busy {
			return core.Errorf(core.CodeUnitBusy, "unit %s already has an active job", id).
				WithDetail("job_id", other).WithHint("wait for the active job to finish")
		}
	}
	for _, id := range ids {
		e.active[id] = jobID
	}
	return nil
}

func (e *Engine) release(jobID string, ids []core.UnitID) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, id := range ids {
		if e.active[id] == jobID {
			delete(e.active, id)
		}
	}
}

// plan orders the steps by depends_on: start and restart run dependencies
// first, stop runs dependents first. Only dependencies inside the planned
// set are ordered; Submit first widens the set with Expand when the
// request asks for dependencies (start) or dependents (stop).
func (e *Engine) plan(action core.Action, views map[string]registry.View) (*core.Plan, error) {
	names := make([]string, 0, len(views))
	units := make([]core.Unit, 0, len(views))
	for n, v := range views {
		names = append(names, n)
		units = append(units, v.Unit)
	}
	deps := core.DependencyMap(units)
	layers, cycle := core.TopoLayers(names, deps)
	if cycle != nil {
		return nil, core.Errorf(core.CodeDependencyCycle, "dependency cycle: %s", strings.Join(cycle, " -> ")).WithDetail("cycle", cycle)
	}
	dependents := map[string][]string{}
	if action == core.ActionStop {
		for n, v := range views {
			for _, d := range v.Unit.Spec.DependsOn {
				if dn := core.DependencyName(d); dn != n {
					if _, inSet := views[dn]; inSet {
						dependents[dn] = append(dependents[dn], n)
					}
				}
			}
		}
		for _, list := range dependents {
			sort.Strings(list)
		}
		for i, j := 0, len(layers)-1; i < j; i, j = i+1, j-1 {
			layers[i], layers[j] = layers[j], layers[i]
		}
	}
	plan := &core.Plan{}
	for _, layer := range layers {
		var steps []core.PlanStep
		for _, n := range layer {
			v := views[n]
			step := core.PlanStep{Unit: v.ID, Action: action}
			if action != core.ActionStop {
				for _, d := range v.Unit.Spec.DependsOn {
					if _, inSet := views[core.DependencyName(d)]; inSet {
						step.WaitFor = append(step.WaitFor, core.Dependency{Unit: core.DependencyName(d), Condition: d.EffectiveCondition()})
						step.BlockedBy = append(step.BlockedBy, core.DependencyName(d))
					}
				}
			} else {
				step.BlockedBy = dependents[n]
			}
			steps = append(steps, step)
		}
		plan.Layers = append(plan.Layers, steps)
	}
	return plan, nil
}

func cloneJob(j *core.Job) *core.Job {
	c := *j
	c.Steps = append([]core.JobStep(nil), j.Steps...)
	c.Targets = append([]core.UnitID(nil), j.Targets...)
	c.Objects = append([]core.ObjectRef(nil), j.Objects...)
	return &c
}

func (e *Engine) persist(j *core.Job) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e.opts.Store.SaveJob(ctx, j); err != nil {
		e.log.Error("save job", "job", j.ID, "err", err)
	}
}

func (e *Engine) audit(j *core.Job, result string, extra ...map[string]any) {
	ex := map[string]any{}
	for _, m := range extra {
		for k, v := range m {
			ex[k] = v
		}
	}
	e.auditWith(j, result, ex)
}

func (e *Engine) auditWith(j *core.Job, result string, extra map[string]any) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	entry := core.AuditEntry{
		Time: e.opts.Clock.Now(), Principal: j.Principal, Action: string(j.Action), Targets: j.Targets,
		Reason: j.Reason, Result: result, JobID: j.ID, RequestID: j.RequestID,
	}
	if j.Decision != nil {
		entry.Decision = j.Decision.Effect
		entry.Details = map[string]any{"policy": j.Decision.Policy, "risk": j.Decision.Risk.String(), "policy_reason": j.Decision.Reason}
		if len(j.Decision.Statements) > 0 {
			entry.Details["statements"] = j.Decision.Statements
		}
		if j.Decision.ReasonCode != "" {
			entry.Details["reason_code"] = j.Decision.ReasonCode
		}
	}
	if j.Plan != nil && j.Plan.Hash != "" {
		if entry.Details == nil {
			entry.Details = map[string]any{}
		}
		entry.Details["plan_hash"] = j.Plan.Hash
		if j.PlanID != "" {
			entry.Details["plan_id"] = j.PlanID
		}
	}
	if j.ApprovalID != "" {
		if entry.Details == nil {
			entry.Details = map[string]any{}
		}
		entry.Details["approval_id"] = j.ApprovalID
	}
	for k, v := range extra {
		if entry.Details == nil {
			entry.Details = map[string]any{}
		}
		entry.Details[k] = v
	}
	if j.Error != nil {
		if entry.Details == nil {
			entry.Details = map[string]any{}
		}
		entry.Details["error"] = j.Error.Message
	}
	if j.Action == core.ActionApply || j.Action == core.ActionDelete {
		if entry.Details == nil {
			entry.Details = map[string]any{}
		}
		// The complete configuration before and after the change.
		entry.Details["spec_before"] = j.SpecBefore
		entry.Details["spec_after"] = j.Spec
	}
	if j.SetEnabled != nil {
		if entry.Details == nil {
			entry.Details = map[string]any{}
		}
		entry.Details["set_enabled"] = *j.SetEnabled
	}
	if len(j.Objects) > 0 {
		if entry.Details == nil {
			entry.Details = map[string]any{}
		}
		entry.Details["objects"] = j.Objects
		if j.Action == core.ActionAdopt {
			// The complete configuration each step writes.
			specs := make([]*core.Unit, 0, len(j.Steps))
			for _, st := range j.Steps {
				specs = append(specs, st.Spec)
			}
			entry.Details["specs_after"] = specs
		}
	}
	if err := e.opts.Store.AppendAudit(ctx, entry); err != nil {
		e.log.Error("append audit", "job", j.ID, "err", err)
	}
}

// publishStep announces a step's state change (job.updated).
func (e *Engine) publishStep(j *core.Job, s core.JobStep) {
	step := map[string]any{"action": string(s.Action), "state": string(s.State), "layer": s.Layer}
	if s.Object != nil {
		step["object"] = *s.Object
	} else {
		step["unit"] = s.Unit
	}
	if s.ErrorCode != "" {
		step["error_code"] = s.ErrorCode
		if s.ErrorParams != nil {
			step["error_params"] = s.ErrorParams
		}
	}
	if !s.StartedAt.IsZero() {
		step["started_at"] = s.StartedAt
	}
	if s.Error != "" {
		step["error"] = s.Error
	}
	if s.SkipCode != "" {
		step["skip_code"] = s.SkipCode
		if s.SkipParams != nil {
			step["skip_params"] = s.SkipParams
		}
	}
	e.opts.Bus.Publish(core.Event{Type: core.EventJobUpdated, JobID: j.ID, Unit: s.Unit, Actor: j.Principal.String(),
		Data: map[string]any{"action": string(j.Action), "state": string(core.JobRunning), "step": step}})
}

func (e *Engine) publish(j *core.Job, t core.EventType) {
	data := map[string]any{"action": string(j.Action), "state": string(j.State), "targets": j.Targets}
	if len(j.Objects) > 0 {
		data["objects"] = j.Objects
	}
	if j.Error != nil {
		data["error"] = j.Error.Message
	}
	e.opts.Bus.Publish(core.Event{Type: t, JobID: j.ID, Actor: j.Principal.String(), Data: data})
}

// run executes a job layer by layer.
func (e *Engine) run(j *core.Job) {
	defer e.wg.Done()
	defer e.release(j.ID, lockIDs(j))
	ctx := context.WithValue(core.WithPrincipal(e.ctx, j.Principal), jobKey{}, j)
	var mu sync.Mutex
	j.State = core.JobRunning
	j.StartedAt = e.opts.Clock.Now()
	e.persist(j)
	e.publish(j, core.EventJobStarted)
	e.log.Info("job started", "job", j.ID, "action", j.Action, "targets", j.Targets, "actor", j.Principal.String(), "reason", j.Reason)

	blockers := stepBlockers(j)
	for li, layer := range j.Plan.Layers {
		var wg sync.WaitGroup
		for _, step := range layer {
			mu.Lock()
			idx := stepIndex(j, step, li)
			if j.Steps[idx].State == core.StepSkipped {
				mu.Unlock()
				continue
			}
			// A unit whose dependency (or, when stopping, whose dependent)
			// failed or was skipped for a failure does not run; the rest of
			// the job goes on.
			if bad := failedBlocker(j, blockers[step.Unit.Name]); bad != "" {
				j.Steps[idx].State = core.StepSkipped
				j.Steps[idx].SkipCode = core.SkipDependencyFailed
				j.Steps[idx].SkipParams = map[string]string{"unit": bad}
				skipped := j.Steps[idx]
				e.persist(cloneJob(j))
				mu.Unlock()
				e.publishStep(j, skipped)
				continue
			}
			mu.Unlock()
			item := core.JobItem{Spec: j.Steps[idx].Spec}
			if step.Object != nil {
				item.Object = *step.Object
			}
			wg.Add(1)
			go func(step core.PlanStep, idx int) {
				defer wg.Done()
				mu.Lock()
				j.Steps[idx].State = core.StepRunning
				j.Steps[idx].StartedAt = e.opts.Clock.Now()
				running := j.Steps[idx]
				// Every step change is persisted (in order, under mu) before
				// it is announced, so a reader of the job record never knows
				// less than an event subscriber.
				e.persist(cloneJob(j))
				mu.Unlock()
				e.publishStep(j, running)
				err := e.guardedStep(ctx, j, step, item)
				mu.Lock()
				j.Steps[idx].FinishedAt = e.opts.Clock.Now()
				if err != nil {
					j.Steps[idx].State = core.StepFailed
					j.Steps[idx].Error = err.Error()
					var se *core.StepError
					var rs core.Reasoned
					switch {
					case errors.As(err, &se):
						j.Steps[idx].ErrorCode, j.Steps[idx].ErrorParams = se.Code, se.Params
					case errors.As(err, &rs):
						j.Steps[idx].ErrorCode, j.Steps[idx].ErrorParams = rs.Reason()
					case step.Object != nil:
						j.Steps[idx].ErrorCode = core.StepErrFailed
					}
				} else {
					j.Steps[idx].State = core.StepSucceeded
				}
				finished := j.Steps[idx]
				e.persist(cloneJob(j))
				mu.Unlock()
				e.publishStep(j, finished)
			}(step, idx)
		}
		wg.Wait()
		e.persist(j)
	}
	// Free the units before the terminal state becomes visible, so a
	// client that sees the job finished can submit the next one at once.
	e.release(j.ID, lockIDs(j))
	j.FinishedAt = e.opts.Clock.Now()
	sum := core.JobSummary{}
	var msgs []string
	for i := range j.Steps {
		switch j.Steps[i].State {
		case core.StepSucceeded:
			sum.Succeeded++
		case core.StepFailed:
			sum.Failed++
			msgs = append(msgs, stepLabel(j.Steps[i])+": "+j.Steps[i].Error)
		case core.StepSkipped:
			sum.Skipped++
		}
	}
	j.Summary = &sum
	if sum.Failed > 0 {
		j.State = core.JobFailed
		j.Error = core.Errorf(core.CodeInternal, "%s", strings.Join(msgs, "; "))
	} else {
		j.State = core.JobSucceeded
	}
	// The audit record is written before the terminal state becomes
	// visible, so whoever sees the job finished also finds its audit.
	e.audit(j, string(j.State))
	e.persist(j)
	e.publish(j, core.EventJobFinished)
	e.log.Info("job finished", "job", j.ID, "state", j.State, "succeeded", sum.Succeeded, "failed", sum.Failed, "skipped", sum.Skipped)
}

// stepBlockers returns, per unit name, the plan's BlockedBy lists.
func stepBlockers(j *core.Job) map[string][]string {
	out := map[string][]string{}
	for _, layer := range j.Plan.Layers {
		for _, s := range layer {
			out[s.Unit.Name] = s.BlockedBy
		}
	}
	return out
}

// failedBlocker returns the first blocker whose step failed or was skipped
// because of a failure.
func failedBlocker(j *core.Job, blockers []string) string {
	for _, b := range blockers {
		for _, s := range j.Steps {
			if s.Unit.Name != b {
				continue
			}
			if s.State == core.StepFailed || (s.State == core.StepSkipped && (s.SkipCode == core.SkipDependencyFailed || s.SkipCode == core.SkipUnsupported)) {
				return b
			}
		}
	}
	return ""
}

// policyTarget is the policy view of a unit. An apply is judged by the
// unit as it is now as well: dropping access_path closes the channel, so
// the policy has to see that the unit is one (ADR-0013).
func (e *Engine) policyTarget(action core.Action, id core.UnitID, v registry.View) core.PolicyTarget {
	t := ptarget(v)
	if action == core.ActionApply {
		if cur, ok := e.opts.Units.Get(id); ok && cur.Unit.Spec.AccessPath {
			t.AccessPath, t.Protected = true, true
		}
	}
	return t
}

// ptarget is the policy view of a unit.
func ptarget(v registry.View) core.PolicyTarget {
	return core.PolicyTarget{ID: v.ID, Protected: v.Unit.Spec.Protected || v.Unit.Spec.AccessPath,
		AccessPath: v.Unit.Spec.AccessPath, Group: v.Unit.Metadata.Group, Tags: v.Unit.Metadata.Tags}
}

// checkImmutable refuses an apply that changes a field the unit schema or
// the provider's schema marks x-ops-immutable (the provider, the
// container, the systemd unit) of an existing unit: such a change would
// silently point the unit at a different object.
func (e *Engine) checkImmutable(ctx context.Context, u core.Unit) error {
	before, err := e.opts.Specs.Get(ctx, u.Metadata.Name)
	if err != nil {
		return nil // a new unit
	}
	var schema []byte
	if p, ok := e.opts.Providers.Get(before.Spec.Provider); ok {
		schema = p.Schema()
	}
	if field := core.ChangedImmutable(before, u, schema); field != "" {
		return core.Errorf(core.CodeInvalidArgument, "%s cannot be changed after the unit was created", field).
			WithDetail("reason", "immutable_field").WithDetail("field", field).
			WithHint("delete the unit and create a new one to manage a different object")
	}
	return nil
}

// blameAdded finds which unit added through with_dependencies or
// with_dependents the policy denies, so the rejection names it. When the
// targets the caller asked for are denied on their own, the decision
// stands as it is.
func (e *Engine) blameAdded(ctx context.Context, principal core.Principal, req core.JobRequest, risk core.Risk,
	views map[string]registry.View, added map[string]string, whole core.Decision) core.Decision {
	var asked []core.PolicyTarget
	for n, v := range views {
		if added[n] == "" {
			asked = append(asked, ptarget(v))
		}
	}
	// Gate decisions: only coverage matters for naming the unit (the
	// conditions were judged on the whole request).
	d, err := e.opts.Policy.Decide(ctx, core.PolicyRequest{Principal: principal, Action: req.Action, Permission: core.ActionPermission(req.Action), Risk: core.ActionRisk(req.Action, len(asked)), Targets: asked, Reason: req.Reason, DryRun: req.DryRun, Gate: true})
	if err != nil || d.Effect == core.EffectDeny {
		return whole
	}
	names := make([]string, 0, len(added))
	for n := range added {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		d, err := e.opts.Policy.Decide(ctx, core.PolicyRequest{Principal: principal, Action: req.Action, Permission: core.ActionPermission(req.Action), Risk: risk, Targets: []core.PolicyTarget{ptarget(views[n])}, Reason: req.Reason, DryRun: req.DryRun, Gate: true})
		if err == nil && d.Effect == core.EffectDeny {
			whole.Reason = fmt.Sprintf("%s %s (added as a %s) is not allowed: %s", req.Action, n, added[n], d.Reason)
			return whole
		}
	}
	whole.Reason = "with the units added for dependencies: " + whole.Reason
	return whole
}

// capabilityFor is the capability an action needs.
var capabilityFor = map[core.Action]core.Capability{
	core.ActionStart: core.CapStart, core.ActionStop: core.CapStop, core.ActionRestart: core.CapRestart,
	core.ActionEnable: core.CapSetBoot, core.ActionDisable: core.CapSetBoot, core.ActionBootPush: core.CapSetBoot,
}

// checkCapabilities refuses a request for an action a target's provider
// never offers for that unit (a read-only system unit cannot be started):
// the caller gets unsupported instead of a job that can only fail. Only
// what the provider declares counts (core.UnitCapabilities), not the
// current state. Changing start-on-boot needs set_boot only for providers
// that mirror it into the external system. Batch requests skip such
// units instead (SkipSatisfied).
func (e *Engine) checkCapabilities(action core.Action, views map[string]registry.View) error {
	need, ok := capabilityFor[action]
	if !ok {
		return nil
	}
	for _, v := range views {
		p, err := e.provider(v)
		if err != nil {
			continue
		}
		if _, mirrors := p.(core.BootToggler); need == core.CapSetBoot && !mirrors {
			continue
		}
		if !core.UnitCapabilities(p, v.Ref()).Has(need) {
			return core.Errorf(core.CodeUnsupported, "unit %s does not support %s", v.ID, need).
				WithDetail("capability", string(need)).WithHint("the unit is read-only for this action (see its capabilities)")
		}
	}
	return nil
}

// satisfied reports whether a batch step needs no work (or cannot be done)
// and why.
func satisfied(action core.Action, v registry.View) (string, map[string]string) {
	capFor := map[core.Action]core.Capability{core.ActionStart: core.CapStart, core.ActionStop: core.CapStop, core.ActionRestart: core.CapRestart}
	if c, ok := capFor[action]; ok && !v.Capabilities.Has(c) {
		return core.SkipUnsupported, map[string]string{"capability": string(c)}
	}
	ph := v.Status.Phase
	switch action {
	case core.ActionStart:
		if ph == core.PhaseRunning || ph == core.PhaseStarting {
			return core.SkipAlreadyRunning, nil
		}
	case core.ActionStop:
		if ph == core.PhaseStopped || ph == core.PhaseExited || ph == core.PhaseFailed {
			return core.SkipAlreadyStopped, nil
		}
	}
	return "", nil
}

func stepIndex(j *core.Job, step core.PlanStep, layer int) int {
	for i, s := range j.Steps {
		if s.Layer != layer || s.Unit != step.Unit {
			continue
		}
		if (s.Object == nil) != (step.Object == nil) || (s.Object != nil && *s.Object != *step.Object) {
			continue
		}
		return i
	}
	return -1
}

// stepLabel names a step's unit or object.
func stepLabel(s core.JobStep) string {
	if s.Object != nil {
		return s.Object.String()
	}
	return s.Unit.Name
}

// guardedStep runs a step and turns a panic in it (a provider's bug)
// into a failed step, so that it costs the step, not the panel
// (SPEC-0013 A6).
func (e *Engine) guardedStep(ctx context.Context, j *core.Job, step core.PlanStep, item core.JobItem) (err error) {
	defer func() {
		if v := recover(); v != nil {
			e.log.Error("job step panicked", "job", j.ID, "unit", step.Unit, "action", step.Action, "panic", fmt.Sprint(v),
				"stack", string(debug.Stack()))
			err = fmt.Errorf("internal error while running the step: %v", v)
		}
	}()
	return e.runStep(ctx, j, step, item)
}

func (e *Engine) runStep(ctx context.Context, j *core.Job, step core.PlanStep, item core.JobItem) error {
	ctx, cancel := context.WithTimeout(ctx, e.opts.StepTimeout)
	defer cancel()
	if step.Object != nil {
		e.mu.Lock()
		exec := e.objects[step.Action]
		e.mu.Unlock()
		return exec(ctx, item)
	}
	for _, d := range step.WaitFor {
		if err := e.waitDependency(ctx, step.Unit.Node, d); err != nil {
			return err
		}
	}
	var v registry.View
	if j.Action == core.ActionApply && j.Spec != nil {
		v = registry.View{ID: step.Unit, Unit: *j.Spec}
	} else {
		var err error
		if v, err = e.opts.Units.Lookup(step.Unit); err != nil {
			return err
		}
	}
	e.mu.Lock()
	exec := e.executors[step.Action]
	e.mu.Unlock()
	return exec(ctx, v, step)
}

// waitDependency waits until a dependency is started (running or a
// completed oneshot) or healthy.
func (e *Engine) waitDependency(ctx context.Context, node string, d core.Dependency) error {
	ctx, cancel := context.WithTimeout(ctx, e.opts.HealthyWaitTimeout)
	defer cancel()
	for {
		v, ok := e.opts.Units.GetByName(d.Unit)
		if ok {
			st := v.Status
			started := st.Phase == core.PhaseRunning || (st.Phase == core.PhaseExited && st.Completed)
			switch d.Condition {
			case core.ConditionHealthy:
				if started && (st.Health == core.HealthHealthy || st.Health == core.HealthDisabled) {
					return nil
				}
			default:
				if started {
					return nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("dependency %s did not become %s: %w", d.Unit, d.Condition, ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (e *Engine) provider(v registry.View) (core.Provider, error) {
	p, ok := e.opts.Providers.Get(v.Unit.Spec.Provider)
	if !ok {
		return nil, core.Errorf(core.CodeProviderUnavailable, "provider %q is not available", v.Unit.Spec.Provider)
	}
	return p, nil
}

func (e *Engine) refresh(ctx context.Context, p core.Provider, v registry.View) {
	obs, err := p.Observe(ctx, v.Ref())
	if err != nil {
		e.opts.Units.ObserveError(v.ID, err)
		return
	}
	e.opts.Units.Observe(obs)
}

func actor(ctx context.Context) string {
	p, _ := core.PrincipalFrom(ctx)
	return p.String()
}

func (e *Engine) execStart(ctx context.Context, v registry.View, _ core.PlanStep) error {
	p, err := e.provider(v)
	if err != nil {
		return err
	}
	if err := e.opts.Units.SetIntent(ctx, v.ID, core.IntentRunning, actor(ctx)); err != nil {
		return err
	}
	// A manual start cancels a pending automatic restore (ADR-0013).
	e.cancelRestore(ctx, p, v)
	err = p.Start(ctx, v.Ref(), core.StartOptions{})
	e.refresh(ctx, p, v)
	if err == nil {
		err = e.applySetEnabled(ctx, v.ID)
	}
	return err
}

// applySetEnabled applies a start/stop job's set_enabled, if any.
func (e *Engine) applySetEnabled(ctx context.Context, id core.UnitID) error {
	j := jobFrom(ctx)
	if j == nil || j.SetEnabled == nil {
		return nil
	}
	return e.setEnabled(ctx, id, *j.SetEnabled)
}

func (e *Engine) execStop(ctx context.Context, v registry.View, _ core.PlanStep) error {
	p, err := e.provider(v)
	if err != nil {
		return err
	}
	if err := e.opts.Units.SetIntent(ctx, v.ID, core.IntentStopped, actor(ctx)); err != nil {
		return err
	}
	err = p.Stop(ctx, v.Ref(), core.StopOptions{})
	e.refresh(ctx, p, v)
	if err == nil {
		err = e.applySetEnabled(ctx, v.ID)
	}
	if err == nil {
		err = e.scheduleRestore(ctx, p, v)
	}
	return err
}

func (e *Engine) execRestart(ctx context.Context, v registry.View, _ core.PlanStep) error {
	p, err := e.provider(v)
	if err != nil {
		return err
	}
	if err := e.opts.Units.SetIntent(ctx, v.ID, core.IntentRunning, actor(ctx)); err != nil {
		return err
	}
	if v.Unit.Spec.AccessPath {
		// The access path gets a watchdog (ADR-0013 section 3): stop, start,
		// wait for recovery; one more start when it does not come back.
		e.cancelRestore(ctx, p, v)
		err = e.restartWithWatchdog(ctx, p, v)
		e.refresh(ctx, p, v)
		return err
	}
	if r, ok := p.(core.Restarter); ok {
		err = r.Restart(ctx, v.Ref())
	} else if err = p.Stop(ctx, v.Ref(), core.StopOptions{}); err == nil {
		err = p.Start(ctx, v.Ref(), core.StartOptions{})
	}
	e.refresh(ctx, p, v)
	return err
}

// execApply writes the spec of an apply job. The reconciler picks the
// change up; a running unit keeps running and uses the new spec at its next
// start.
func (e *Engine) execApply(ctx context.Context, v registry.View, _ core.PlanStep) error {
	j := jobFrom(ctx)
	preset := false
	if j != nil && j.InitialIntent != "" {
		if _, exists := e.opts.Units.Get(v.ID); !exists {
			// A unit created with a given intent (adoption: the object's
			// state now) has it before it first appears.
			if err := e.opts.Units.PresetIntent(ctx, v.ID, j.InitialIntent, actor(ctx)); err != nil {
				return err
			}
			preset = true
		}
	}
	if err := e.opts.Specs.Put(ctx, v.Unit); err != nil {
		if preset {
			e.opts.Units.DropPresetIntent(ctx, v.ID)
		}
		return err
	}
	if j == nil || !j.RestartAfter {
		return nil
	}
	// "Save and restart": restart a running unit with the saved spec.
	cur, ok := e.opts.Units.Get(v.ID)
	if !ok || !cur.Status.Phase.Active() {
		return nil
	}
	p, err := e.provider(v)
	if err != nil {
		return err
	}
	if err := p.Stop(ctx, v.Ref(), core.StopOptions{}); err != nil {
		return fmt.Errorf("restart after save: %w", err)
	}
	err = p.Start(ctx, v.Ref(), core.StartOptions{})
	e.refresh(ctx, p, v)
	return err
}

// execSetBoot changes spec.enabled; the unit is not started or stopped.
// For providers that mirror start-on-boot into the external system
// (BootToggler), that setting is changed first (A6: the panel switch is
// the container's restart policy).
func (e *Engine) execSetBoot(on bool) StepFunc {
	return func(ctx context.Context, v registry.View, _ core.PlanStep) error {
		return e.setEnabled(ctx, v.ID, on)
	}
}

func (e *Engine) setEnabled(ctx context.Context, id core.UnitID, on bool) error {
	if err := e.pushBoot(ctx, id, on); err != nil {
		return err
	}
	return e.setSpecEnabled(ctx, id, on)
}

// pushBoot sets the external boot setting when the provider mirrors it.
func (e *Engine) pushBoot(ctx context.Context, id core.UnitID, on bool) error {
	v, err := e.opts.Units.Lookup(id)
	if err != nil {
		return err
	}
	p, err := e.provider(v)
	if err != nil {
		return err
	}
	bt, ok := p.(core.BootToggler)
	if !ok {
		return nil
	}
	if err := bt.SetBoot(ctx, v.Ref(), on); err != nil {
		return fmt.Errorf("set boot setting: %w", err)
	}
	e.refresh(ctx, p, v)
	return nil
}

// setSpecEnabled writes spec.enabled only.
func (e *Engine) setSpecEnabled(ctx context.Context, id core.UnitID, on bool) error {
	if e.opts.Specs == nil {
		return core.NewError(core.CodeUnsupported, "no spec store")
	}
	u, err := e.opts.Specs.Get(ctx, id.Name)
	if err != nil {
		return err
	}
	if u.Spec.Enabled == on {
		return nil
	}
	u.Spec.Enabled = on
	return e.opts.Specs.Put(ctx, u)
}

// execBootPush resolves a boot mismatch in favour of the panel: the
// external setting follows spec.enabled; the spec is not changed.
func (e *Engine) execBootPush(ctx context.Context, v registry.View, _ core.PlanStep) error {
	if v.Status.BootSetting == nil {
		return core.Errorf(core.CodeUnsupported, "unit %s has no external boot setting", v.ID)
	}
	return e.pushBoot(ctx, v.ID, v.Unit.Spec.Enabled)
}

// execBootPull resolves a boot mismatch in favour of the external system:
// spec.enabled follows its setting; the external system is not changed.
func (e *Engine) execBootPull(ctx context.Context, v registry.View, _ core.PlanStep) error {
	bs := v.Status.BootSetting
	if bs == nil {
		return core.Errorf(core.CodeUnsupported, "unit %s has no external boot setting", v.ID)
	}
	return e.setSpecEnabled(ctx, v.ID, bs.Enabled)
}

type jobKey struct{}

func jobFrom(ctx context.Context) *core.Job {
	j, _ := ctx.Value(jobKey{}).(*core.Job)
	return j
}

// execDelete stops the unit (whole process tree) and then removes its spec.
// Providers declaring StopsBeforeDelete false (docker) are not stopped:
// only the panel's configuration goes.
func (e *Engine) execDelete(ctx context.Context, v registry.View, _ core.PlanStep) error {
	if p, ok := e.opts.Providers.Get(v.Unit.Spec.Provider); ok && core.StopsBeforeDelete(p) {
		if err := e.opts.Units.SetIntent(ctx, v.ID, core.IntentStopped, actor(ctx)); err != nil {
			return err
		}
		if err := p.Stop(ctx, v.Ref(), core.StopOptions{}); err != nil {
			return fmt.Errorf("stop before delete: %w", err)
		}
		e.refresh(ctx, p, v)
	}
	return e.opts.Specs.Delete(ctx, v.ID.Name)
}

// Close stops accepting jobs and waits up to timeout for running jobs;
// after that their contexts are cancelled.
func (e *Engine) Close(timeout time.Duration) {
	e.mu.Lock()
	e.closed = true
	e.mu.Unlock()
	done := make(chan struct{})
	go func() { e.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
		e.cancel()
		<-done
	}
	e.cancel()
}
