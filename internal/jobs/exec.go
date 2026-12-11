package jobs

import (
	"context"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/registry"
)

// checkExec refuses an apply whose spec changes the execution fields of
// the unit's current definition (all of them for a new unit) unless the
// principal holds units:exec (SPEC-0012 3.1). The check runs while the
// request is prepared, so a dry run, a submission and the approval of a
// ticket all get the same answer, and nothing waits for approval.
func (e *Engine) checkExec(ctx context.Context, principal core.Principal, spec *core.Unit) error {
	if spec == nil {
		return nil
	}
	var before *core.Unit
	if e.opts.Specs != nil {
		if cur, err := e.opts.Specs.Get(ctx, spec.Metadata.Name); err == nil && cur.Spec.Provider == spec.Spec.Provider {
			before = &cur
		}
	}
	return e.checkExecFields(ctx, principal, before, *spec)
}

// checkExecFields asks the policy whether principal may hold units:exec
// when after changes execution fields of before (nil: a new unit). Only
// user principals can: units:exec is in the forbidden zone.
func (e *Engine) checkExecFields(ctx context.Context, principal core.Principal, before *core.Unit, after core.Unit) error {
	fields := registry.ExecChanges(before, after)
	if len(fields) == 0 {
		return nil
	}
	id := after.ID(e.opts.Units.Node())
	t := core.PolicyTarget{ID: id, Protected: after.Spec.Protected || after.Spec.AccessPath, AccessPath: after.Spec.AccessPath,
		Group: after.Metadata.Group, Tags: after.Metadata.Tags}
	d, err := e.opts.Policy.Decide(ctx, core.PolicyRequest{Principal: principal, Action: core.ActionApply, Permission: core.PermUnitsExec,
		Risk: core.RiskForbidden, Targets: []core.PolicyTarget{t}, Source: core.SourceFrom(ctx), Gate: true})
	if err == nil && d.Effect == core.EffectAllow {
		return nil
	}
	list := make([]core.FieldError, 0, len(fields))
	for _, f := range fields {
		list = append(list, core.FieldError{Field: f, Code: core.FieldExecHumanOnly, Message: "only a person can change this execution field"})
	}
	if err == nil && d.ReasonCode != core.ReasonForbiddenZone {
		return core.Errorf(core.CodeForbidden, "denied by policy %s: %s", d.Policy, d.Reason).
			WithDetail("permission", string(core.PermUnitsExec)).WithDetail("fields", list)
	}
	return core.NewError(core.CodeForbiddenZone, "only a person can define what a unit executes (command, environment, working directory, runtime, cmd health check)").
		WithDetail("reason_code", core.ReasonExecHumanOnly).WithDetail("permission", string(core.PermUnitsExec)).
		WithDetail("fields", list).
		WithHint("a person makes this change in a browser session or on the local socket; other fields can still be changed")
}

// execHumanOnly reports whether err is checkExec's refusal.
func execHumanOnly(err error) bool {
	e := core.AsError(err)
	return e != nil && e.Code == core.CodeForbiddenZone && e.Details["reason_code"] == core.ReasonExecHumanOnly
}

// ExecFields lists the execution fields a request would change, compared
// with the current definitions (each adopted unit with none), in
// ExecFields order and without repeats. The approval page marks a ticket
// that has any; approving it never runs it.
func (e *Engine) ExecFields(ctx context.Context, req core.JobRequest) []string {
	var units []core.Unit
	switch {
	case req.Action == core.ActionApply && req.Spec != nil:
		units = append(units, *req.Spec)
	case req.Action == core.ActionAdopt:
		for _, it := range req.Items {
			if it.Spec != nil {
				units = append(units, *it.Spec)
			}
		}
	}
	seen := map[string]bool{}
	for _, u := range units {
		var before *core.Unit
		if req.Action == core.ActionApply && e.opts.Specs != nil {
			if cur, err := e.opts.Specs.Get(ctx, u.Metadata.Name); err == nil && cur.Spec.Provider == u.Spec.Provider {
				before = &cur
			}
		}
		for _, f := range registry.ExecChanges(before, u) {
			seen[f] = true
		}
	}
	var out []string
	for _, f := range registry.ExecFields {
		if seen[f.Path] {
			out = append(out, f.Path)
		}
	}
	return out
}
