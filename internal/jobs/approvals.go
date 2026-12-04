package jobs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Aimang2002/hearth/internal/core"
	"github.com/Aimang2002/hearth/internal/registry"
)

// --- plans (require_plan) ---------------------------------------------------------

type planRecord struct {
	principal string
	hash      string
	expires   time.Time
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// stateVersion is a unit's state version for the plan hash: its phase,
// intent and spec. A change of any of them (someone stopped it, edited it)
// makes an earlier plan stale; health flapping does not.
func stateVersion(v registry.View) string {
	b, _ := json.Marshal(v.Unit)
	sum := sha256.Sum256(b)
	return fmt.Sprintf("%s/%s/%s", v.Status.Phase, v.Status.Intent, hex.EncodeToString(sum[:8]))
}

// planHash is the content hash of a prepared request (SPEC-0007 3.1):
// the request (action, targets, options, spec, items), the plan's steps
// in order, the steps skipped at planning time and the state version of
// every unit in the plan.
func (e *Engine) planHash(pr *prepared) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\n%s\n", pr.job.Action, requestHash(pr.req))
	for li, layer := range pr.job.Plan.Layers {
		for _, s := range layer {
			obj := ""
			if s.Object != nil {
				obj = s.Object.String()
			}
			fmt.Fprintf(h, "L%d %s %s %s %s\n", li, s.Unit, obj, s.Action, s.Added)
		}
	}
	for _, s := range pr.job.Steps {
		fmt.Fprintf(h, "S %s %s %s\n", s.Unit, s.State, s.SkipCode)
	}
	names := make([]string, 0, len(pr.views))
	for n := range pr.views {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(h, "V %s %s\n", pr.views[n].ID, stateVersion(pr.views[n]))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// rememberPlan gives a dry run's plan an id its principal can execute
// within PlanTTL.
//
// The table is bounded (maxPlans, SPEC-0013 A4): expired plans go first
// (they are the oldest, every plan lives PlanTTL); beyond the bound the
// oldest live plan is dropped and its id answers "expired". One warning
// per minute counts the dropped plans.
func (e *Engine) rememberPlan(p core.Principal, hash string) string {
	now := e.opts.Clock.Now()
	id := "plan_" + randomHex(10)
	e.mu.Lock()
	for {
		k, r, ok := e.plans.Oldest()
		if !ok || r.expires.After(now) {
			break
		}
		e.plans.Delete(k)
	}
	e.plans.Put(id, planRecord{principal: p.String(), hash: hash, expires: now.Add(core.PlanTTL)})
	dropped := 0
	if now.Sub(e.plansWarned) >= time.Minute {
		if dropped = e.plans.TakeEvicted(); dropped > 0 {
			e.plansWarned = now
		}
	}
	e.mu.Unlock()
	if dropped > 0 {
		e.log.Warn("in-memory table full: least recently used entries dropped", "table", "plans", "dropped", dropped, "limit", maxPlans)
	}
	return id
}

// maxPlans bounds the dry runs' plan ids kept in memory.
const maxPlans = 10000

// checkPlan judges a request's plan_id against the plan it would run now.
func (e *Engine) checkPlan(p core.Principal, id, hash string) core.PlanStatus {
	if id == "" {
		return core.PlanNone
	}
	now := e.opts.Clock.Now()
	e.mu.Lock()
	r, ok := e.plans.Get(id)
	e.mu.Unlock()
	switch {
	case !ok || !r.expires.After(now) || r.principal != p.String():
		return core.PlanExpired
	case r.hash != hash:
		return core.PlanStale
	}
	return core.PlanValid
}

// --- approval tickets -------------------------------------------------------------

func approvalNotFound(id string) error {
	return core.Errorf(core.CodeNotFound, "approval %q not found", id)
}

// requestApproval records a job a require_approval statement sent to a
// user: the job waits as pending_approval, the ticket carries the plan and
// is announced (approval.created, the notifier sends the reminder). The
// budget is charged now (SPEC-0007 3.2 step 5).
func (e *Engine) requestApproval(ctx context.Context, req core.JobRequest, job *core.Job, principal core.Principal) (*core.Job, error) {
	job.State = core.JobPendingApproval
	if e.opts.Approvals == nil {
		e.persist(job)
		e.audit(job, "pending_approval")
		return job, nil
	}
	now := e.opts.Clock.Now()
	a := core.Approval{ID: "apr_" + randomHex(8), JobID: job.ID, State: core.ApprovalPending, Principal: principal,
		Chain: principal.ChainList(), Reason: job.Reason, Action: job.Action, Targets: job.Targets, Objects: job.Objects,
		Plan: job.Plan, PlanHash: job.Plan.Hash, Risk: job.Decision.Risk, CreatedAt: now, ExpiresAt: now.Add(e.opts.ApprovalExpiry)}
	if e.opts.Quiet != nil {
		if end, in := e.opts.Quiet(now); in {
			a.Night = true
			a.ExpiresAt = now.Add(e.opts.NightApprovalExpiry)
			if alt := end.Add(e.opts.ApprovalExpiry); alt.After(a.ExpiresAt) {
				a.ExpiresAt = alt
			}
		}
	}
	stmts := principal.EffectiveStatements()
	for _, i := range job.Decision.Statements {
		if i >= 0 && i < len(stmts) && stmts[i].Effect == core.EffectRequireApproval {
			a.Statements = append(a.Statements, core.MatchedStatement{Index: i, Statement: stmts[i]})
		}
	}
	stored := req
	stored.DryRun, stored.IdempotencyKey, stored.PlanID = false, "", ""
	a.Request, a.SkipSatisfied = stored, req.SkipSatisfied
	job.ApprovalID = a.ID
	if err := e.opts.Store.SaveJob(ctx, job); err != nil {
		e.releaseKey(ctx, principal, req)
		return nil, err
	}
	if err := e.opts.Approvals.SaveApproval(ctx, a); err != nil {
		job.State, job.FinishedAt = core.JobFailed, now
		job.Error = core.WrapError(core.CodeInternal, err, "could not store the approval ticket")
		e.persist(job)
		return nil, err
	}
	e.recordUsage(ctx, principal, *job.Decision)
	e.audit(job, "pending_approval", map[string]any{"expires_at": a.ExpiresAt})
	e.publishApproval(core.EventApprovalCreated, a)
	return job, nil
}

func (e *Engine) releaseKey(ctx context.Context, principal core.Principal, req core.JobRequest) {
	if req.IdempotencyKey != "" {
		_ = e.opts.Store.ReleaseIdempotencyKey(context.WithoutCancel(ctx), principal.String(), req.IdempotencyKey)
	}
}

func (e *Engine) publishApproval(t core.EventType, a core.Approval) {
	data := map[string]any{"id": a.ID, "job_id": a.JobID, "state": string(a.State), "action": string(a.Action),
		"targets": a.Targets, "expires_at": a.ExpiresAt, "requester": a.Principal.String()}
	if a.Principal.Name != "" {
		data["requester_name"] = a.Principal.Name
	}
	if a.Reason != "" {
		data["reason"] = a.Reason
	}
	if len(a.Objects) > 0 {
		data["objects"] = a.Objects
	}
	if a.Night {
		data["night"] = true
	}
	if a.ResultCode != "" {
		data["result_code"] = a.ResultCode
	}
	e.opts.Bus.Publish(core.Event{Type: t, JobID: a.JobID, Actor: a.Principal.String(), Data: data})
}

// GetApproval returns a ticket.
func (e *Engine) GetApproval(ctx context.Context, id string) (*core.Approval, error) {
	if e.opts.Approvals == nil {
		return nil, approvalNotFound(id)
	}
	return e.opts.Approvals.GetApproval(ctx, id)
}

// ListApprovals lists tickets, newest first.
func (e *Engine) ListApprovals(ctx context.Context, q core.ApprovalQuery) ([]core.Approval, error) {
	if e.opts.Approvals == nil {
		return []core.Approval{}, nil
	}
	return e.opts.Approvals.ListApprovals(ctx, q)
}

// CountPending counts the tickets waiting for a decision.
func (e *Engine) CountPending(ctx context.Context) (int, error) {
	if e.opts.Approvals == nil {
		return 0, nil
	}
	return e.opts.Approvals.CountApprovals(ctx, core.ApprovalPending)
}

// decider returns the user deciding a ticket: the decision is fixed in
// code to user principals, whatever any statement or configuration says
// (SPEC-0007 3.2 step 4).
func decider(ctx context.Context) (core.Principal, error) {
	p, ok := core.PrincipalFrom(ctx)
	if !ok {
		return core.Principal{}, core.NewError(core.CodeUnauthenticated, "no principal in request context")
	}
	if p.Kind != core.PrincipalUser {
		return core.Principal{}, core.NewError(core.CodeForbiddenZone, "only a user can approve or reject an approval ticket").
			WithDetail("reason_code", core.ReasonForbiddenZone).WithHint("a person decides on the web page")
	}
	return p, nil
}

// pendingTicket loads a ticket and its job and checks it can be decided.
func (e *Engine) pendingTicket(ctx context.Context, id string) (*core.Approval, *core.Job, error) {
	if e.opts.Approvals == nil {
		return nil, nil, approvalNotFound(id)
	}
	a, err := e.opts.Approvals.GetApproval(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if a.State == core.ApprovalPending && !a.ExpiresAt.After(e.opts.Clock.Now()) {
		e.expire(ctx, a)
	}
	if a.State != core.ApprovalPending {
		return nil, nil, core.Errorf(core.CodeConflict, "approval %s is %s", a.ID, a.State).
			WithDetail("state", string(a.State)).WithHint("only a pending ticket can be decided")
	}
	j, err := e.opts.Store.GetJob(ctx, a.JobID)
	if err != nil {
		return nil, nil, err
	}
	if j.State != core.JobPendingApproval {
		return nil, nil, core.Errorf(core.CodeConflict, "the job of approval %s is %s", a.ID, j.State)
	}
	return a, j, nil
}

// Approve approves a ticket on behalf of the user in ctx and runs its job
// (SPEC-0007 3.2): not while automation is paused; the plan is computed
// again and must hash the same, and the access path level and the switch
// are checked again; the budget is not charged again. A changed plan
// invalidates the ticket (plan_stale) and nothing runs.
func (e *Engine) Approve(ctx context.Context, id, comment string) (*core.Approval, error) {
	user, err := decider(ctx)
	if err != nil {
		return nil, err
	}
	e.deciding.Lock()
	defer e.deciding.Unlock()
	a, job, err := e.pendingTicket(ctx, id)
	if err != nil {
		return nil, err
	}
	if e.opts.Paused != nil && e.opts.Paused() {
		return nil, core.NewError(core.CodeConflict, "automation is paused: no ticket can be approved until a user resumes it").
			WithDetail("reason_code", core.ReasonAutomationPaused).WithHint("resume automation first, or reject the ticket")
	}
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return nil, core.NewError(core.CodeUnavailable, "job engine is shutting down")
	}
	// The requester as it is now (SPEC-0014 2.2): deleted, disabled or
	// revoked, the ticket cannot run; otherwise its current statements
	// judge the change, and the job runs as it.
	requester := a.Principal
	if e.opts.Principals != nil {
		cur, err := e.opts.Principals.Current(ctx, a.Principal)
		if core.IsCode(err, core.CodeNotFound) {
			msg := "the requester no longer exists or its credential was revoked: " + err.Error()
			e.invalidate(ctx, a, job, user, comment, core.ReasonRequesterGone, msg)
			return a, core.NewError(core.CodeConflict, msg).WithDetail("reason_code", core.ReasonRequesterGone).
				WithHint("the ticket was invalidated; nothing ran")
		}
		if err != nil {
			return nil, err
		}
		requester = cur
	}
	rctx := core.WithPrincipal(ctx, requester)
	again := a.Request
	again.SkipSatisfied = a.SkipSatisfied
	pr, err := e.prepare(rctx, requester, again)
	if err != nil && execHumanOnly(err) {
		// The ticket defines what a unit executes, which no approval can
		// hand to a token or an agent (SPEC-0012 3.1).
		e.invalidate(ctx, a, job, user, comment, core.ReasonExecHumanOnly, "only a person can define what a unit executes")
		return a, err
	}
	if err != nil {
		e.invalidate(ctx, a, job, user, comment, core.ReasonPlanStale, "the plan cannot be made again: "+err.Error())
		return a, core.Errorf(core.CodeConflict, "the plan cannot be made again: %v", err).WithDetail("reason_code", core.ReasonPlanStale)
	}
	if pr.job.Plan.Hash != a.PlanHash {
		e.invalidate(ctx, a, job, user, comment, core.ReasonPlanStale, "the plan changed since the ticket was created")
		return a, core.NewError(core.CodeConflict, "the plan changed since the ticket was created; the requester has to ask again").
			WithDetail("reason_code", core.ReasonPlanStale)
	}
	if rc, ok := e.opts.Policy.(core.Rechecker); ok {
		if r := rc.Recheck(ctx, core.PolicyRequest{Principal: requester, Action: a.Action, Permission: core.ActionPermission(a.Action),
			Risk: pr.risk, Targets: pr.ptargets, ClosesAccessPath: pr.closes}); r != nil {
			if r.Code == core.ReasonAutomationPaused {
				return nil, core.NewError(core.CodeConflict, "automation is paused").WithDetail("reason_code", r.Code)
			}
			e.invalidate(ctx, a, job, user, comment, r.Code, r.Message)
			return a, core.Errorf(core.CodeForbidden, "%s", r.Message).WithDetail("reason_code", r.Code)
		}
	}
	if why := e.stillAllowed(ctx, requester, again, pr); why != "" {
		msg := "the requester's current permissions no longer allow this change: " + why
		e.invalidate(ctx, a, job, user, comment, core.ReasonRequesterNarrowed, msg)
		return a, core.NewError(core.CodeConflict, msg).WithDetail("reason_code", core.ReasonRequesterNarrowed).
			WithHint("the ticket was invalidated; nothing ran")
	}
	job.Principal = requester
	job.Targets, job.Plan.Layers, job.Plan.Warnings, job.Steps = pr.job.Targets, pr.job.Plan.Layers, pr.job.Plan.Warnings, pr.job.Steps
	if pr.views != nil {
		job.Preflight = e.preflight(rctx, again, job, pr.views)
	}
	if busy := e.acquire(job.ID, lockIDs(job)); busy != nil {
		return nil, busy
	}
	now := e.opts.Clock.Now()
	a.State, a.DecidedAt, a.DecidedBy, a.Comment = core.ApprovalApproved, now, &user, comment
	if err := e.opts.Approvals.SaveApproval(ctx, *a); err != nil {
		e.release(job.ID, lockIDs(job))
		return nil, err
	}
	job.State = core.JobQueued
	if err := e.opts.Store.SaveJob(ctx, job); err != nil {
		e.release(job.ID, lockIDs(job))
		return nil, err
	}
	e.audit(job, "approved", map[string]any{"approved_by": user.String(), "comment": comment})
	e.publishApproval(core.EventApprovalUpdated, *a)
	e.wg.Add(1)
	go e.run(job)
	return a, nil
}

// stillAllowed checks, when a ticket is approved, that the requester's
// current statements still allow every permission the change needs on
// its targets: the forbidden zone, deny, coverage and the bounds of
// delegation and narrowed sessions (a gate decision). The conditions
// were judged, and the budget charged, when the ticket was created. It
// returns why not, or "".
func (e *Engine) stillAllowed(ctx context.Context, p core.Principal, req core.JobRequest, pr *prepared) string {
	for _, perm := range core.RequestPermissions(req, pr.effects...) {
		d, err := e.opts.Policy.Decide(ctx, core.PolicyRequest{Principal: p, Action: req.Action, Permission: perm, Risk: pr.risk,
			Targets: pr.ptargets, ClosesAccessPath: pr.closes, Source: core.SourceFrom(ctx), Gate: true})
		if err != nil {
			return "policy error: " + err.Error()
		}
		if d.Effect == core.EffectDeny {
			return d.Reason
		}
	}
	return ""
}

// Reject rejects a ticket on behalf of the user in ctx; comment (why) is
// required. Rejecting works while automation is paused.
func (e *Engine) Reject(ctx context.Context, id, comment string) (*core.Approval, error) {
	user, err := decider(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(comment) == "" {
		return nil, core.NewError(core.CodeInvalidArgument, "a rejection needs a reason")
	}
	e.deciding.Lock()
	defer e.deciding.Unlock()
	a, job, err := e.pendingTicket(ctx, id)
	if err != nil {
		return nil, err
	}
	now := e.opts.Clock.Now()
	a.State, a.DecidedAt, a.DecidedBy, a.Comment, a.ResultCode = core.ApprovalRejected, now, &user, comment, core.ReasonApprovalRejected
	if err := e.opts.Approvals.SaveApproval(ctx, *a); err != nil {
		return nil, err
	}
	e.finishUnapproved(job, core.ReasonApprovalRejected, "rejected by "+user.String()+": "+comment, map[string]any{"rejected_by": user.String(), "comment": comment})
	e.publishApproval(core.EventApprovalUpdated, *a)
	return a, nil
}

// invalidate ends a ticket a user approved whose re-check failed.
func (e *Engine) invalidate(ctx context.Context, a *core.Approval, job *core.Job, user core.Principal, comment, code, msg string) {
	a.State, a.DecidedAt, a.DecidedBy, a.Comment, a.ResultCode = core.ApprovalInvalidated, e.opts.Clock.Now(), &user, comment, code
	if err := e.opts.Approvals.SaveApproval(ctx, *a); err != nil {
		e.log.Error("save approval", "approval", a.ID, "err", err)
	}
	e.finishUnapproved(job, code, msg, map[string]any{"approved_by": user.String()})
	e.publishApproval(core.EventApprovalUpdated, *a)
}

// expire ends a ticket nobody decided in time: it counts as rejected.
func (e *Engine) expire(ctx context.Context, a *core.Approval) {
	a.State, a.ResultCode = core.ApprovalExpired, core.ReasonApprovalExpired
	if err := e.opts.Approvals.SaveApproval(ctx, *a); err != nil {
		e.log.Error("save approval", "approval", a.ID, "err", err)
		return
	}
	if job, err := e.opts.Store.GetJob(ctx, a.JobID); err == nil && job.State == core.JobPendingApproval {
		e.finishUnapproved(job, core.ReasonApprovalExpired, "the approval ticket expired at "+a.ExpiresAt.UTC().Format(time.RFC3339), nil)
	}
	e.publishApproval(core.EventApprovalUpdated, *a)
}

// finishUnapproved ends a pending job that will not run: rejected with
// policy_denied and the reason code (approval_rejected, approval_expired,
// plan_stale, ...), so the requester learns it from GET /jobs/{id} or the
// job.finished event.
func (e *Engine) finishUnapproved(job *core.Job, code, msg string, extra map[string]any) {
	job.State, job.FinishedAt = core.JobRejected, e.opts.Clock.Now()
	job.Error = core.Errorf(core.CodePolicyDenied, "not approved: %s", msg).WithDetail("reason_code", code)
	e.persist(job)
	e.audit(job, strings.TrimPrefix(code, "approval_"), extra)
	e.publish(job, core.EventJobFinished)
}

// ExpireApprovals expires the pending tickets whose time has passed.
func (e *Engine) ExpireApprovals(ctx context.Context) {
	if e.opts.Approvals == nil {
		return
	}
	e.deciding.Lock()
	defer e.deciding.Unlock()
	list, err := e.opts.Approvals.ListApprovals(ctx, core.ApprovalQuery{States: []core.ApprovalState{core.ApprovalPending}, Limit: 1000})
	if err != nil {
		e.log.Error("list pending approvals", "err", err)
		return
	}
	now := e.opts.Clock.Now()
	for i := range list {
		if !list[i].ExpiresAt.After(now) {
			e.expire(ctx, &list[i])
		}
	}
}

// RunApprovals expires tickets every ApprovalSweep until ctx is done.
func (e *Engine) RunApprovals(ctx context.Context) {
	e.ExpireApprovals(ctx)
	t := e.opts.Clock.NewTicker(e.opts.ApprovalSweep)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
			e.ExpireApprovals(ctx)
		}
	}
}
