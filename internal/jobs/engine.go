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
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/events"
	"github.com/Aimang2002/operations/internal/registry"
)

// Store is what the engine persists to.
type Store interface {
	core.JobStore
	core.AuditLog
}

// StepFunc executes one plan step for one unit. It runs with the step
// timeout in ctx and the principal of the job in ctx.
type StepFunc func(ctx context.Context, unit registry.View, step core.PlanStep) error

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
	closed    bool
}

var _ core.JobSubmitter = (*Engine)(nil)

// New creates an engine with the built-in start, stop and restart
// executors.
func New(opts Options) *Engine {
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
	ctx, cancel := context.WithCancel(context.Background())
	e := &Engine{opts: opts, log: opts.Logger.With("component", "jobs"), ctx: ctx, cancel: cancel,
		active: map[core.UnitID]string{}, executors: map[core.Action]StepFunc{}}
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
			return err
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
	_, known := e.executors[req.Action]
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return nil, core.NewError(core.CodeUnavailable, "job engine is shutting down")
	}
	if !known {
		return nil, core.Errorf(core.CodeInvalidArgument, "unknown action %q", req.Action)
	}
	if req.Spec != nil && req.Action != core.ActionApply {
		return nil, core.NewError(core.CodeInvalidArgument, "a spec payload is only valid for unit.apply")
	}
	if req.Action == core.ActionApply {
		if req.Spec == nil {
			return nil, core.NewError(core.CodeInvalidArgument, "unit.apply needs a spec")
		}
		spec := *req.Spec
		if spec.APIVersion == "" {
			spec.APIVersion = core.APIVersion
		}
		if spec.Kind == "" {
			spec.Kind = core.KindUnit
		}
		if err := e.opts.Specs.Check(ctx, spec); err != nil {
			return nil, err
		}
		id := spec.ID(e.opts.Units.Node())
		for _, t := range req.Targets {
			if t != id {
				return nil, core.Errorf(core.CodeInvalidArgument, "target %s does not match the spec (%s)", t, id)
			}
		}
		req.Spec = &spec
		req.Targets = []core.UnitID{id}
	}
	if req.SetEnabled != nil && req.Action != core.ActionStart && req.Action != core.ActionStop {
		return nil, core.NewError(core.CodeInvalidArgument, "set_enabled is only valid for start and stop")
	}
	if req.RestartAfter && req.Action != core.ActionApply {
		return nil, core.NewError(core.CodeInvalidArgument, "restart_after is only valid for unit.apply")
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
	planAction := req.Action
	if planAction == core.ActionBootStart {
		planAction = core.ActionStart
	}
	plan, err := e.plan(planAction, views)
	if err != nil {
		return nil, err
	}
	ptargets := make([]core.PolicyTarget, 0, len(targets))
	for _, id := range targets {
		v := views[id.Name]
		ptargets = append(ptargets, core.PolicyTarget{ID: id, Protected: v.Unit.Spec.Protected, Group: v.Unit.Metadata.Group, Tags: v.Unit.Metadata.Tags})
	}
	risk := core.ActionRisk(req.Action, len(targets))
	if req.SetEnabled != nil && risk < core.RiskR2 {
		// Changing start-on-boot is R2; the combined job takes the higher level.
		risk = core.RiskR2
	}
	decision, err := e.opts.Policy.Decide(ctx, core.PolicyRequest{Principal: principal, Action: req.Action, Risk: risk, Targets: ptargets, Reason: req.Reason, DryRun: req.DryRun})
	if err != nil {
		// Fail closed.
		decision = core.Decision{Effect: core.EffectDeny, Reason: "policy error: " + err.Error(), Policy: e.opts.Policy.Name(), Risk: risk}
	}
	plan.Risk = decision.Risk
	plan.RequiresApproval = decision.Effect == core.EffectRequireApproval

	job := &core.Job{
		ID: newID(), Action: req.Action, Targets: targets, Principal: principal, Reason: req.Reason,
		ReasonCode: req.ReasonCode, ReasonParams: req.ReasonParams,
		DryRun: req.DryRun, IdempotencyKey: req.IdempotencyKey, RequestID: req.RequestID,
		Decision: &decision, Plan: plan, CreatedAt: e.opts.Clock.Now(), Spec: req.Spec,
		RestartAfter: req.RestartAfter, SetEnabled: req.SetEnabled,
	}
	if req.Action == core.ActionApply || req.Action == core.ActionDelete {
		if before, err := e.opts.Specs.Get(ctx, targets[0].Name); err == nil {
			job.SpecBefore = &before
		}
	}
	// The preflight looks at the file system; only principals allowed to
	// make the change may see its answers.
	if decision.Effect == core.EffectAllow {
		job.Preflight = e.preflight(ctx, req, job, views)
	}
	for li, layer := range plan.Layers {
		for _, s := range layer {
			step := core.JobStep{Unit: s.Unit, Action: s.Action, Layer: li, State: core.StepPending}
			if req.SkipSatisfied {
				if code, params := satisfied(s.Action, views[s.Unit.Name]); code != "" {
					step.State, step.SkipCode, step.SkipParams = core.StepSkipped, code, params
				}
			}
			job.Steps = append(job.Steps, step)
		}
	}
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

	switch decision.Effect {
	case core.EffectDeny:
		job.State = core.JobRejected
		job.FinishedAt = job.CreatedAt
		job.Error = core.Errorf(core.CodePolicyDenied, "denied by policy %s: %s", decision.Policy, decision.Reason)
		e.persist(job)
		e.audit(job, "rejected")
		return job, job.Error
	case core.EffectRequireApproval:
		// Approvals arrive in M5; the job is recorded and not executed.
		job.State = core.JobPendingApproval
		e.persist(job)
		e.audit(job, "pending_approval")
		return job, nil
	}

	if busy := e.acquire(job.ID, targets); busy != nil {
		if req.IdempotencyKey != "" {
			_ = e.opts.Store.ReleaseIdempotencyKey(context.WithoutCancel(ctx), principal.String(), req.IdempotencyKey)
		}
		return nil, busy
	}
	job.State = core.JobQueued
	if err := e.opts.Store.SaveJob(ctx, job); err != nil {
		e.release(job.ID, targets)
		if req.IdempotencyKey != "" {
			_ = e.opts.Store.ReleaseIdempotencyKey(context.WithoutCancel(ctx), principal.String(), req.IdempotencyKey)
		}
		return nil, err
	}
	e.audit(job, "queued")
	snapshot := cloneJob(job)
	e.wg.Add(1)
	go e.run(job)
	return snapshot, nil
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
// first, stop runs dependents first. Only dependencies inside the target
// set are ordered; dependencies outside it are neither started nor waited
// for (orchestration across the whole graph is M3).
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
	return &c
}

func (e *Engine) persist(j *core.Job) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e.opts.Store.SaveJob(ctx, j); err != nil {
		e.log.Error("save job", "job", j.ID, "err", err)
	}
}

func (e *Engine) audit(j *core.Job, result string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	entry := core.AuditEntry{
		Time: e.opts.Clock.Now(), Principal: j.Principal, Action: string(j.Action), Targets: j.Targets,
		Reason: j.Reason, Result: result, JobID: j.ID, RequestID: j.RequestID,
	}
	if j.Decision != nil {
		entry.Decision = j.Decision.Effect
		entry.Details = map[string]any{"policy": j.Decision.Policy, "risk": j.Decision.Risk.String(), "policy_reason": j.Decision.Reason}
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
	if err := e.opts.Store.AppendAudit(ctx, entry); err != nil {
		e.log.Error("append audit", "job", j.ID, "err", err)
	}
}

// publishStep announces a step's state change (job.updated).
func (e *Engine) publishStep(j *core.Job, s core.JobStep) {
	step := map[string]any{"unit": s.Unit, "action": string(s.Action), "state": string(s.State), "layer": s.Layer}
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
	if j.Error != nil {
		data["error"] = j.Error.Message
	}
	e.opts.Bus.Publish(core.Event{Type: t, JobID: j.ID, Actor: j.Principal.String(), Data: data})
}

// run executes a job layer by layer.
func (e *Engine) run(j *core.Job) {
	defer e.wg.Done()
	defer e.release(j.ID, j.Targets)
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
			idx := stepIndex(j, step.Unit, li)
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
				err := e.runStep(ctx, j, step)
				mu.Lock()
				j.Steps[idx].FinishedAt = e.opts.Clock.Now()
				if err != nil {
					j.Steps[idx].State = core.StepFailed
					j.Steps[idx].Error = err.Error()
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
	e.release(j.ID, j.Targets)
	j.FinishedAt = e.opts.Clock.Now()
	sum := core.JobSummary{}
	var msgs []string
	for i := range j.Steps {
		switch j.Steps[i].State {
		case core.StepSucceeded:
			sum.Succeeded++
		case core.StepFailed:
			sum.Failed++
			msgs = append(msgs, j.Steps[i].Unit.Name+": "+j.Steps[i].Error)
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

func stepIndex(j *core.Job, id core.UnitID, layer int) int {
	for i, s := range j.Steps {
		if s.Unit == id && s.Layer == layer {
			return i
		}
	}
	return -1
}

func (e *Engine) runStep(ctx context.Context, j *core.Job, step core.PlanStep) error {
	ctx, cancel := context.WithTimeout(ctx, e.opts.StepTimeout)
	defer cancel()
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
	if err := e.opts.Specs.Put(ctx, v.Unit); err != nil {
		return err
	}
	j := jobFrom(ctx)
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
