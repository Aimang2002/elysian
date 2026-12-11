// Package policy holds the policy registry and the built-in policy.
package policy

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// Registry is the Policy registry.
type Registry = core.Registry[core.Policy]

// NewRegistry returns a registry containing the built-in policy b.
func NewRegistry(b Builtin) *Registry {
	r := core.NewRegistry[core.Policy]("policy")
	_ = r.Register(BuiltinName, b)
	return r
}

// BuiltinName is the name of the built-in policy.
const BuiltinName = "builtin"

// Builtin is the built-in policy (ADR-0014 section 2, SPEC-0007 3.1). It
// decides in this order:
//
//  1. the forbidden zone (core.ForbiddenZone: tokens:manage, policy:manage,
//     automation:resume, approvals:decide, agents:manage, units:exec,
//     notify:manage) is for user principals only, fixed in code;
//  2. an explicit deny statement covering the permission and a target;
//  3. coverage: an allow or require_approval statement must hold the
//     permission and cover every target (default deny), the refusal names
//     the first target not covered;
//  4. conditions: a statement whose conditions do not hold does not match;
//     a target no statement matches is refused with the condition's
//     reason code (budget_exhausted, cooldown, blast_radius,
//     outside_time_window, source_ip, plan_required, plan_stale);
//  5. the access path level (ADR-0013, SPEC-0005 A4);
//  6. the effect: require_approval wins over allow, so one matching
//     require_approval statement sends the change to a user;
//  7. the automation switch: while paused, changes by agents, tokens and
//     alert runbooks (system:alert/*) are refused (automation_paused).
//
// Users act through their role's statements (admin: everything), system
// principals hold everything outside the forbidden zone, tokens and agents
// their own statements. The risk is computed and recorded. PermNone
// requests are allowed for any principal. A gate request (PolicyRequest.
// Gate) skips steps 4, 6 and 7: the job engine decides the change itself.
//
// The zero value works: no access path check, the system clock and time
// zone, no budgets recorded (every budget is untouched) and automation
// running.
type Builtin struct {
	// AccessPath is step 5 (nil: always go on).
	AccessPath AccessPathCheck
	// Clock and Location: time_window and the budget window (default the
	// system clock and time.Local, the panel's time zone).
	Clock    core.Clock
	Location *time.Location
	// Usage counts budgets and cooldowns (nil: nothing is counted).
	Usage *Ledger
	// Automation is step 7 (nil: never paused).
	Automation *Switch
}

var (
	_ core.Policy        = Builtin{}
	_ core.Explainer     = Builtin{}
	_ core.UsageRecorder = Builtin{}
	_ core.UsageReporter = Builtin{}
	_ core.Rechecker     = Builtin{}
)

// Name implements core.Policy.
func (Builtin) Name() string { return BuiltinName }

// Decide implements core.Policy.
func (b Builtin) Decide(ctx context.Context, req core.PolicyRequest) (core.Decision, error) {
	x, err := b.Explain(ctx, req)
	return x.Decision, err
}

func (b Builtin) now() time.Time {
	if b.Clock == nil {
		return time.Now()
	}
	return b.Clock.Now()
}

func (b Builtin) loc() *time.Location {
	if b.Location == nil {
		return time.Local
	}
	return b.Location
}

// trace builds an explanation step by step.
type trace struct {
	x core.Explanation
}

func (t *trace) step(n int, name, result, detail, code string) {
	t.x.Steps = append(t.x.Steps, core.ExplainStep{Step: n, Name: name, Result: result, Detail: detail, ReasonCode: code})
}

func (t *trace) deny(n int, name, reason, code string) (core.Explanation, error) {
	t.x.Decision.Effect, t.x.Decision.Reason, t.x.Decision.ReasonCode = core.EffectDeny, reason, code
	t.step(n, name, core.StepDeny, reason, code)
	return t.x, nil
}

// Step names.
const (
	stepForbidden  = "forbidden_zone"
	stepDeny       = "deny"
	stepCoverage   = "coverage"
	stepConditions = "conditions"
	stepAccessPath = "access_path"
	stepEffect     = "effect"
	stepAutomation = "automation"
)

// Explain implements core.Explainer: Decide with the trace of every step.
func (b Builtin) Explain(_ context.Context, req core.PolicyRequest) (core.Explanation, error) {
	risk := req.Risk
	p := req.Principal
	if p.Kind == core.PrincipalAgent {
		for _, t := range req.Targets {
			if t.Protected && risk < core.RiskR3 {
				risk = core.RiskR3
			}
		}
	}
	tr := &trace{x: core.Explanation{Decision: core.Decision{Policy: BuiltinName, Risk: risk, Effect: core.EffectDeny},
		Steps: []core.ExplainStep{}, Statements: []core.StatementTrace{}}}
	d := &tr.x.Decision
	perm := req.Permission
	switch {
	case p.IsZero():
		return tr.deny(1, stepForbidden, "no principal", "")
	case perm == "":
		return tr.deny(1, stepForbidden, "the request names no permission", "")
	case perm == core.PermNone:
		d.Effect, d.Reason = core.EffectAllow, "open to every principal"
		return tr.x, nil
	case !perm.Known():
		return tr.deny(1, stepForbidden, "unknown permission "+string(perm), "")
	}
	// 1. Forbidden zone: fixed in code, whatever the statements say.
	if perm.Forbidden() && p.Kind != core.PrincipalUser {
		return tr.deny(1, stepForbidden, string(perm)+" is in the forbidden zone: only a user may do it", core.ReasonForbiddenZone)
	}
	tr.step(1, stepForbidden, core.StepPass, "", "")
	if p.Kind == core.PrincipalSystem && len(p.Statements) == 0 {
		// A system principal with statements (an alert runbook's
		// just-in-time grant) is judged by them like a token below.
		// The manager's own components hold every permission outside the
		// forbidden zone, but the access path level still applies (the
		// reconciler must not become a way around `locked`, ADR-0013),
		// and alert runbooks obey the automation switch.
		tr.step(2, stepDeny, core.StepSkip, "system principal", "")
		tr.step(3, stepCoverage, core.StepSkip, "system principal", "")
		tr.step(4, stepConditions, core.StepSkip, "system principal", "")
		if refusal := b.accessPath(req); refusal != nil {
			return tr.deny(5, stepAccessPath, refusal.Message, refusal.Code)
		}
		tr.step(5, stepAccessPath, core.StepPass, "", "")
		tr.step(6, stepEffect, string(core.EffectAllow), "system principal", "")
		if b.paused(req) {
			return tr.deny(7, stepAutomation, "automation is paused: changes by "+p.String()+" are refused until a user resumes it", core.ReasonAutomationPaused)
		}
		tr.step(7, stepAutomation, core.StepPass, "", "")
		d.Effect, d.Reason = core.EffectAllow, "system principal"
		return tr.x, nil
	}
	stmts := p.EffectiveStatements()
	ids := make([]core.UnitID, 0, len(req.Targets))
	for _, t := range req.Targets {
		ids = append(ids, t.ID)
	}
	for i, s := range stmts {
		st := core.StatementTrace{Index: i, Effect: s.Effect, Holds: slices.Contains(s.Permissions, perm)}
		if st.Holds {
			for _, id := range ids {
				if s.Resources.Covers(id) {
					st.Covers = append(st.Covers, id.String())
				}
			}
		}
		tr.x.Statements = append(tr.x.Statements, st)
	}
	// 2. Explicit deny.
	for i, s := range stmts {
		if s.Effect != core.EffectDeny || !slices.Contains(s.Permissions, perm) {
			continue
		}
		if len(ids) == 0 && s.Resources.All {
			tr.x.Statements[i].Matched = true
			d.Statements = []int{i}
			return tr.deny(2, stepDeny, fmt.Sprintf("%s is explicitly denied (statement %d)", perm, i), "")
		}
		for _, id := range ids {
			if s.Resources.Covers(id) {
				tr.x.Statements[i].Matched = true
				d.Statements = []int{i}
				return tr.deny(2, stepDeny, fmt.Sprintf("%s on %s is explicitly denied (statement %d)", perm, id, i), "")
			}
		}
	}
	tr.step(2, stepDeny, core.StepPass, "", "")
	// 3. Coverage by allow and require_approval statements.
	var cands []int
	for i, s := range stmts {
		if s.Effect != core.EffectDeny && slices.Contains(s.Permissions, perm) {
			cands = append(cands, i)
		}
	}
	if len(cands) == 0 {
		return tr.deny(3, stepCoverage, fmt.Sprintf("no statement grants %s", perm), "")
	}
	for _, id := range ids {
		covered := false
		for _, i := range cands {
			if stmts[i].Resources.Covers(id) {
				covered = true
				break
			}
		}
		if !covered {
			return tr.deny(3, stepCoverage, fmt.Sprintf("%s does not cover %s", perm, id), "")
		}
	}
	// Delegation and narrowed sessions: the effective permissions are the
	// intersection with every bound (SPEC-0007 3.3).
	if ok, why := p.BoundsAllow(perm, ids); !ok {
		return tr.deny(3, stepCoverage, "intersection: "+why, "")
	}
	tr.step(3, stepCoverage, core.StepPass, "", "")
	if req.Gate {
		for i := range tr.x.Statements {
			tr.x.Statements[i].Matched = slices.Contains(cands, i)
		}
		tr.step(4, stepConditions, core.StepSkip, "decided by the job", "")
		// The access path level does not depend on the job's expansion:
		// refuse at the route already (also a dry run's answer).
		if refusal := b.accessPath(req); refusal != nil {
			return tr.deny(5, stepAccessPath, refusal.Message, refusal.Code)
		}
		d.Effect, d.Reason = core.EffectAllow, "a statement holds "+string(perm)+"; the job decides the change"
		return tr.x, nil
	}
	// 4. Conditions.
	now := b.now()
	pkey := p.String()
	change := perm.Change()
	type cond struct {
		ok      bool
		failed  string
		detail  string
		cooling map[core.UnitID]time.Time
	}
	res := map[int]*cond{}
	for _, i := range cands {
		s := stmts[i]
		c := &cond{ok: true}
		res[i] = c
		key := StatementKey(i, s)
		if u := b.usage(pkey, i, s, now); u != nil {
			tr.x.Statements[i].Usage = u
		}
		if s.Conditions.IsZero() {
			continue
		}
		k := s.Conditions
		fail := func(code, detail string) {
			if c.ok {
				c.ok, c.failed, c.detail = false, code, detail
			}
		}
		if w := k.TimeWindow; w != nil && !w.Contains(now.In(b.loc())) {
			fail(core.ReasonOutsideTimeWindow, fmt.Sprintf("only %s-%s %s", w.From, w.To, strings.Join(w.Days, ",")))
		}
		if len(k.SourceIPs) > 0 && !core.SourceMatches(k.SourceIPs, req.Source) {
			src := req.Source
			if src == "" {
				src = "unknown"
			}
			fail(core.ReasonSourceIP, "source "+src+" is not in source_ips")
		}
		if change {
			if k.MaxUnitsPerJob > 0 && len(ids) > k.MaxUnitsPerJob {
				fail(core.ReasonBlastRadius, fmt.Sprintf("%d units, at most %d per job", len(ids), k.MaxUnitsPerJob))
			}
			if k.RequirePlan && !req.DryRun {
				switch req.Plan {
				case core.PlanValid:
				case core.PlanStale:
					fail(core.ReasonPlanStale, "the plan changed since the dry run; plan again")
				case core.PlanExpired:
					fail(core.ReasonPlanRequired, fmt.Sprintf("plan_id is unknown or older than %s; plan again", core.PlanTTL))
				default:
					fail(core.ReasonPlanRequired, "run a dry run first and send its plan.id as plan_id")
				}
			}
			if k.MaxPerHour > 0 {
				if n, _ := b.Usage.used(pkey, key, now.Add(-time.Hour)); n >= k.MaxPerHour {
					fail(core.ReasonBudgetExhausted, fmt.Sprintf("%d of %d changes in the last hour", n, k.MaxPerHour))
				}
			}
			if cd := k.CooldownPerUnit.D(); cd > 0 {
				for _, id := range ids {
					if last, ok := b.Usage.lastUse(pkey, key, id.String()); ok && last.Add(cd).After(now) {
						if c.cooling == nil {
							c.cooling = map[core.UnitID]time.Time{}
						}
						c.cooling[id] = last.Add(cd)
					}
				}
			}
		}
		if !c.ok {
			tr.x.Statements[i].Failed = c.failed
		}
	}
	// A statement matches a target when it covers it, its conditions hold
	// and the target is not cooling down under it.
	matches := func(i int, id core.UnitID) bool {
		c := res[i]
		if !c.ok || !stmts[i].Resources.Covers(id) {
			return false
		}
		_, cooling := c.cooling[id]
		return !cooling
	}
	why := func(id *core.UnitID) (string, string) {
		for _, i := range cands {
			c := res[i]
			if id != nil && !stmts[i].Resources.Covers(*id) {
				continue
			}
			if !c.ok {
				return c.failed, fmt.Sprintf("statement %d: %s", i, c.detail)
			}
			if id != nil {
				if until, ok := c.cooling[*id]; ok {
					return core.ReasonCooldown, fmt.Sprintf("statement %d: %s changed less than %s ago, wait until %s", i, id, stmts[i].Conditions.CooldownPerUnit, until.In(b.loc()).Format("15:04:05"))
				}
			}
		}
		return "", "no statement matches"
	}
	// chosen: per target (or once without targets), the statements that
	// match it, by effect.
	type pick struct {
		approval []int
		allow    []int
	}
	pickFor := func(id *core.UnitID) pick {
		var pk pick
		for _, i := range cands {
			ok := res[i].ok
			if id != nil {
				ok = matches(i, *id)
			}
			if !ok {
				continue
			}
			if stmts[i].Effect == core.EffectRequireApproval {
				pk.approval = append(pk.approval, i)
			} else {
				pk.allow = append(pk.allow, i)
			}
		}
		return pk
	}
	var picks []pick
	var units [][]core.UnitID
	if len(ids) == 0 {
		pk := pickFor(nil)
		if len(pk.approval)+len(pk.allow) == 0 {
			code, detail := why(nil)
			return tr.deny(4, stepConditions, fmt.Sprintf("%s: %s (%s)", perm, code, detail), code)
		}
		picks, units = append(picks, pk), append(units, nil)
	}
	for _, id := range ids {
		pk := pickFor(&id)
		if len(pk.approval)+len(pk.allow) == 0 {
			code, detail := why(&id)
			return tr.deny(4, stepConditions, fmt.Sprintf("%s on %s: %s (%s)", perm, id, code, detail), code)
		}
		picks, units = append(picks, pk), append(units, []core.UnitID{id})
	}
	tr.step(4, stepConditions, core.StepPass, "", "")
	// 5. Access path level.
	if refusal := b.accessPath(req); refusal != nil {
		return tr.deny(5, stepAccessPath, refusal.Message, refusal.Code)
	}
	tr.step(5, stepAccessPath, core.StepPass, "", "")
	// 6. Effect: require_approval wins over allow, target by target; the
	// first matching statement of the winning effect is charged.
	effect := core.EffectAllow
	charged := map[int][]core.UnitID{}
	for n, pk := range picks {
		i := -1
		if len(pk.approval) > 0 {
			effect = core.EffectRequireApproval
			i = pk.approval[0]
		} else {
			i = pk.allow[0]
		}
		charged[i] = append(charged[i], units[n]...)
	}
	idx := make([]int, 0, len(charged))
	for i := range charged {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	d.Statements = idx
	for _, i := range idx {
		tr.x.Statements[i].Matched = true
		s := stmts[i]
		if change && s.Conditions != nil && (s.Conditions.MaxPerHour > 0 || s.Conditions.CooldownPerUnit > 0) {
			d.Usage = append(d.Usage, core.StatementUse{Index: i, Key: StatementKey(i, s), Units: charged[i]})
		}
	}
	tr.step(6, stepEffect, string(effect), fmt.Sprintf("statements %v", idx), "")
	// 7. Automation switch.
	if b.paused(req) {
		return tr.deny(7, stepAutomation, "automation is paused: changes by "+p.String()+" are refused until a user resumes it", core.ReasonAutomationPaused)
	}
	tr.step(7, stepAutomation, core.StepPass, "", "")
	d.Effect = effect
	switch {
	case effect == core.EffectRequireApproval:
		d.Reason = fmt.Sprintf("statement %v requires a user's approval for %s", idx, perm)
	case p.Kind == core.PrincipalUser:
		d.Reason = string(p.Role) + " user holds " + string(perm)
	default:
		d.Reason = "a statement grants " + string(perm)
	}
	return tr.x, nil
}

func (b Builtin) accessPath(req core.PolicyRequest) *core.Refusal {
	if b.AccessPath == nil {
		return nil
	}
	return b.AccessPath(req)
}

// paused reports whether step 7 refuses req.
func (b Builtin) paused(req core.PolicyRequest) bool {
	return !req.Gate && b.Automation.Paused() && core.PausedBy(req.Principal) &&
		req.Permission.Change() && req.Permission != core.PermAutomationPause
}

// usage is a statement's budget and cooldown state (nil without either).
func (b Builtin) usage(pkey string, i int, s core.Statement, now time.Time) *core.StatementUsage {
	k := s.Conditions
	if k == nil || (k.MaxPerHour == 0 && k.CooldownPerUnit == 0) {
		return nil
	}
	key := StatementKey(i, s)
	u := &core.StatementUsage{Index: i, MaxPerHour: k.MaxPerHour, Cooldown: k.CooldownPerUnit}
	n, oldest := b.Usage.used(pkey, key, now.Add(-time.Hour))
	u.Used = n
	if k.MaxPerHour > 0 {
		left := max(k.MaxPerHour-n, 0)
		u.Remaining = &left
		if n > 0 {
			u.ResetsAt = oldest.Add(time.Hour)
		}
	}
	u.Cooling = b.Usage.cooling(pkey, key, k.CooldownPerUnit.D(), now)
	return u
}

// StatementUsage implements core.UsageReporter.
func (b Builtin) StatementUsage(p core.Principal) []core.StatementUsage {
	if p.Kind == core.PrincipalSystem {
		return nil
	}
	now := b.now()
	var out []core.StatementUsage
	for i, s := range p.EffectiveStatements() {
		if u := b.usage(p.String(), i, s, now); u != nil {
			out = append(out, *u)
		}
	}
	return out
}

// RecordUsage implements core.UsageRecorder: one budget record per charged
// statement and one cooldown record per unit.
func (b Builtin) RecordUsage(ctx context.Context, p core.Principal, d core.Decision) error {
	if b.Usage == nil || len(d.Usage) == 0 {
		return nil
	}
	now := b.now()
	var recs []core.UsageRecord
	for _, u := range d.Usage {
		recs = append(recs, core.UsageRecord{Principal: p.String(), Statement: u.Key, Time: now})
		for _, id := range u.Units {
			recs = append(recs, core.UsageRecord{Principal: p.String(), Statement: u.Key, Unit: id.String(), Time: now})
		}
	}
	return b.Usage.Add(ctx, recs)
}

// Recheck implements core.Rechecker: the access path level and the
// automation switch, as they are now.
func (b Builtin) Recheck(_ context.Context, req core.PolicyRequest) *core.Refusal {
	if refusal := b.accessPath(req); refusal != nil {
		return refusal
	}
	if b.paused(req) {
		return &core.Refusal{Code: core.ReasonAutomationPaused, Message: "automation is paused"}
	}
	return nil
}
