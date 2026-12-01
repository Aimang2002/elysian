package policy

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

var cst = time.FixedZone("CST", 8*3600)

// clock is a manual clock for the conditions.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}
func (c *clock) set(t time.Time) {
	c.mu.Lock()
	c.now = t
	c.mu.Unlock()
}
func (c *clock) add(d time.Duration) { c.set(c.Now().Add(d)) }
func (c *clock) AfterFunc(d time.Duration, f func()) core.Timer {
	return time.AfterFunc(d, f)
}
func (c *clock) NewTicker(d time.Duration) core.Ticker { return nil }

func newPolicy(t *testing.T, at time.Time) (Builtin, *clock) {
	t.Helper()
	c := &clock{now: at}
	l, err := NewLedger(context.Background(), nil, c)
	if err != nil {
		t.Fatal(err)
	}
	sw, err := NewSwitch(context.Background(), nil, c)
	if err != nil {
		t.Fatal(err)
	}
	return Builtin{Clock: c, Location: cst, Usage: l, Automation: sw}, c
}

func cond(perm core.Permission, effect core.Effect, c core.Conditions) core.Statement {
	return core.Statement{Permissions: []core.Permission{perm}, Resources: all, Effect: effect, Conditions: &c}
}

func ask(p core.Principal, perm core.Permission, tg ...core.UnitID) core.PolicyRequest {
	return core.PolicyRequest{Principal: p, Permission: perm, Risk: core.PermissionRisk[perm], Targets: targets(tg...), Source: "198.51.100.7"}
}

// charge runs a request like the job engine: decide, then record the
// usage of an allowed change.
func charge(t *testing.T, b Builtin, req core.PolicyRequest) core.Decision {
	t.Helper()
	d, err := b.Decide(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if d.Effect != core.EffectDeny && !req.DryRun {
		if err := b.RecordUsage(context.Background(), req.Principal, d); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

// TestConditions covers each condition with a match, a miss and its
// boundary, on an injected clock (SPEC-0007 4, A1).
func TestConditions(t *testing.T) {
	monday2330 := time.Date(2026, 11, 30, 23, 30, 0, 0, cst) // a Monday
	type step struct {
		at      time.Duration // clock offset from the start
		req     func(p core.Principal) core.PolicyRequest
		want    core.Effect
		code    string
		charged bool // record usage when allowed
	}
	cases := []struct {
		name  string
		start time.Time
		stmt  core.Statement
		steps []step
	}{
		{"budget: exactly used up, then the window slides", monday2330,
			cond(core.PermUnitsControl, core.EffectAllow, core.Conditions{MaxPerHour: 2}),
			[]step{
				{0, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsControl, proc) }, core.EffectAllow, "", true},
				{time.Minute, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsControl, docker) }, core.EffectAllow, "", true},
				// The budget is exactly used up.
				{2 * time.Minute, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsControl, sysd) }, core.EffectDeny, core.ReasonBudgetExhausted, true},
				// A dry run is judged but never charged.
				{2 * time.Minute, func(p core.Principal) core.PolicyRequest {
					r := ask(p, core.PermUnitsControl, sysd)
					r.DryRun = true
					return r
				}, core.EffectDeny, core.ReasonBudgetExhausted, false},
				// Reads are not changes: no budget.
				{2 * time.Minute, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsRead, sysd) }, core.EffectDeny, "", false},
				// One second before the first change leaves the hour: still out.
				{time.Hour - time.Second, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsControl, sysd) }, core.EffectDeny, core.ReasonBudgetExhausted, true},
				// Exactly one hour later the first one has left the window.
				{time.Hour, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsControl, sysd) }, core.EffectAllow, "", true},
			}},
		{"cooldown: per unit, just expired", monday2330,
			cond(core.PermUnitsControl, core.EffectAllow, core.Conditions{CooldownPerUnit: core.Duration(10 * time.Minute)}),
			[]step{
				{0, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsControl, proc) }, core.EffectAllow, "", true},
				{5 * time.Minute, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsControl, proc) }, core.EffectDeny, core.ReasonCooldown, true},
				// Another unit is not cooling.
				{5 * time.Minute, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsControl, docker) }, core.EffectAllow, "", true},
				{10*time.Minute - time.Second, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsControl, proc) }, core.EffectDeny, core.ReasonCooldown, true},
				{10 * time.Minute, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsControl, proc) }, core.EffectAllow, "", true},
			}},
		{"blast radius: at the limit and one over", monday2330,
			cond(core.PermUnitsControl, core.EffectAllow, core.Conditions{MaxUnitsPerJob: 2}),
			[]step{
				{0, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsControl, proc, docker) }, core.EffectAllow, "", true},
				{0, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsControl, proc, docker, sysd) }, core.EffectDeny, core.ReasonBlastRadius, true},
			}},
		{"time window crossing midnight, on the day it starts", monday2330,
			cond(core.PermUnitsControl, core.EffectAllow, core.Conditions{TimeWindow: &core.TimeWindow{Days: []string{"mon"}, From: "23:00", To: "08:00"}}),
			[]step{
				{0, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsControl, proc) }, core.EffectAllow, "", false},
				// Tuesday 07:59 still belongs to Monday's window.
				{8*time.Hour + 29*time.Minute, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsControl, proc) }, core.EffectAllow, "", false},
				// 08:00 is the end (exclusive).
				{8*time.Hour + 30*time.Minute, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsControl, proc) }, core.EffectDeny, core.ReasonOutsideTimeWindow, false},
				// Tuesday 23:30 is Tuesday's evening: not listed.
				{24 * time.Hour, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsControl, proc) }, core.EffectDeny, core.ReasonOutsideTimeWindow, false},
				// The window applies to reads too.
				{24 * time.Hour, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsRead, proc) }, core.EffectDeny, core.ReasonOutsideTimeWindow, false},
			}},
		{"source ips: CIDR, local, unknown", monday2330,
			cond(core.PermUnitsControl, core.EffectAllow, core.Conditions{SourceIPs: []string{"198.51.100.0/24", "local"}}),
			[]step{
				{0, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsControl, proc) }, core.EffectAllow, "", false},
				{0, func(p core.Principal) core.PolicyRequest {
					r := ask(p, core.PermUnitsControl, proc)
					r.Source = "local"
					return r
				}, core.EffectAllow, "", false},
				{0, func(p core.Principal) core.PolicyRequest {
					r := ask(p, core.PermUnitsControl, proc)
					r.Source = "203.0.113.9"
					return r
				}, core.EffectDeny, core.ReasonSourceIP, false},
				{0, func(p core.Principal) core.PolicyRequest {
					r := ask(p, core.PermUnitsControl, proc)
					r.Source = ""
					return r
				}, core.EffectDeny, core.ReasonSourceIP, false},
			}},
		{"require_plan: none, expired, stale, valid, dry run", monday2330,
			cond(core.PermUnitsStop, core.EffectAllow, core.Conditions{RequirePlan: true}),
			[]step{
				{0, func(p core.Principal) core.PolicyRequest { return ask(p, core.PermUnitsStop, proc) }, core.EffectDeny, core.ReasonPlanRequired, false},
				{0, func(p core.Principal) core.PolicyRequest {
					r := ask(p, core.PermUnitsStop, proc)
					r.Plan = core.PlanExpired
					return r
				}, core.EffectDeny, core.ReasonPlanRequired, false},
				{0, func(p core.Principal) core.PolicyRequest {
					r := ask(p, core.PermUnitsStop, proc)
					r.Plan = core.PlanStale
					return r
				}, core.EffectDeny, core.ReasonPlanStale, false},
				{0, func(p core.Principal) core.PolicyRequest {
					r := ask(p, core.PermUnitsStop, proc)
					r.Plan = core.PlanValid
					return r
				}, core.EffectAllow, "", false},
				{0, func(p core.Principal) core.PolicyRequest {
					r := ask(p, core.PermUnitsStop, proc)
					r.DryRun = true
					return r
				}, core.EffectAllow, "", false},
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, clk := newPolicy(t, c.start)
			p := tokenWith(core.Statement{Permissions: []core.Permission{core.PermUnitsRead}, Resources: all, Effect: core.EffectAllow,
				Conditions: c.stmt.Conditions}, c.stmt)
			if c.stmt.Permissions[0] == core.PermUnitsControl && c.stmt.Conditions.MaxPerHour > 0 {
				// The read statement has no budget of its own here.
				p = tokenWith(c.stmt)
			}
			for i, s := range c.steps {
				clk.set(c.start.Add(s.at))
				req := s.req(p)
				var d core.Decision
				if s.charged {
					d = charge(t, b, req)
				} else {
					d, _ = b.Decide(context.Background(), req)
				}
				if d.Effect != s.want || d.ReasonCode != s.code {
					t.Fatalf("step %d: %s %q (%s), want %s %q", i, d.Effect, d.ReasonCode, d.Reason, s.want, s.code)
				}
				if s.code != "" && !strings.Contains(d.Reason, s.code) {
					t.Fatalf("step %d: the refusal %q does not name %s", i, d.Reason, s.code)
				}
			}
		})
	}
}

// TestEffectPrecedence: deny over require_approval over allow; a
// statement whose conditions fail does not match and the next one may.
func TestEffectPrecedence(t *testing.T) {
	b, _ := newPolicy(t, time.Date(2026, 11, 30, 12, 0, 0, 0, cst))
	allowStop := core.Statement{Permissions: []core.Permission{core.PermUnitsStop}, Resources: all, Effect: core.EffectAllow}
	approveStop := core.Statement{Permissions: []core.Permission{core.PermUnitsStop}, Resources: all, Effect: core.EffectRequireApproval}
	denyDocker := core.Statement{Permissions: []core.Permission{core.PermUnitsStop}, Resources: dockerR, Effect: core.EffectDeny}
	approveDocker := core.Statement{Permissions: []core.Permission{core.PermUnitsStop}, Resources: dockerR, Effect: core.EffectRequireApproval}
	cases := []struct {
		name  string
		stmts []core.Statement
		tg    []core.UnitID
		want  core.Effect
		idx   []int
	}{
		{"allow alone", []core.Statement{allowStop}, []core.UnitID{proc}, core.EffectAllow, []int{0}},
		{"require_approval beats allow", []core.Statement{allowStop, approveStop}, []core.UnitID{proc}, core.EffectRequireApproval, []int{1}},
		{"require_approval beats allow, either order", []core.Statement{approveStop, allowStop}, []core.UnitID{proc}, core.EffectRequireApproval, []int{0}},
		{"deny beats require_approval", []core.Statement{approveStop, denyDocker}, []core.UnitID{docker}, core.EffectDeny, []int{1}},
		{"deny beats allow", []core.Statement{allowStop, denyDocker}, []core.UnitID{docker}, core.EffectDeny, []int{1}},
		{"one target needing approval sends the job", []core.Statement{allowStop, approveDocker}, []core.UnitID{proc, docker}, core.EffectRequireApproval, []int{0, 1}},
		{"approval only where it covers", []core.Statement{allowStop, approveDocker}, []core.UnitID{proc}, core.EffectAllow, []int{0}},
		{"failed conditions fall through to the next statement",
			[]core.Statement{cond(core.PermUnitsStop, core.EffectAllow, core.Conditions{MaxUnitsPerJob: 1}), approveStop},
			[]core.UnitID{proc, docker}, core.EffectRequireApproval, []int{1}},
		{"a require_approval statement whose conditions fail does not match",
			[]core.Statement{cond(core.PermUnitsStop, core.EffectRequireApproval, core.Conditions{SourceIPs: []string{"10.0.0.0/8"}}), allowStop},
			[]core.UnitID{proc}, core.EffectAllow, []int{1}},
	}
	for _, c := range cases {
		d, err := b.Decide(context.Background(), ask(tokenWith(c.stmts...), core.PermUnitsStop, c.tg...))
		if err != nil || d.Effect != c.want || !equalInts(d.Statements, c.idx) {
			t.Errorf("%s: %s %v (%s), want %s %v", c.name, d.Effect, d.Statements, d.Reason, c.want, c.idx)
		}
	}
	// With no matching statement the refusal names the condition.
	d, _ := b.Decide(context.Background(), ask(tokenWith(cond(core.PermUnitsStop, core.EffectRequireApproval, core.Conditions{MaxUnitsPerJob: 1})), core.PermUnitsStop, proc, docker))
	if d.Effect != core.EffectDeny || d.ReasonCode != core.ReasonBlastRadius {
		t.Fatalf("refusal %+v", d)
	}
}

// aiOps is the "AI 运维" grant of SPEC-0007 3.3 (the template itself
// arrives with batch 2).
func aiOps() []core.Statement {
	return []core.Statement{
		{Permissions: []core.Permission{core.PermUnitsRead, core.PermLogsRead, core.PermJobsRead, core.PermBootsRead, core.PermAlertsRead, core.PermAuditRead},
			Resources: all, Effect: core.EffectAllow},
		{Permissions: []core.Permission{core.PermUnitsControl, core.PermAlertsAck, core.PermAutomationPause}, Resources: all, Effect: core.EffectAllow,
			Conditions: &core.Conditions{MaxPerHour: 10, CooldownPerUnit: core.Duration(10 * time.Minute)}},
		{Permissions: []core.Permission{core.PermUnitsStop, core.PermGroupsWrite, core.PermUnitsEdit, core.PermUnitsDelete, core.PermInboxManage, core.PermAlertsRules},
			Resources: all, Effect: core.EffectRequireApproval, Conditions: &core.Conditions{RequirePlan: true}},
		{Permissions: []core.Permission{core.PermAccessPathClose}, Resources: all, Effect: core.EffectDeny},
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestAutomationSwitch: while paused, changes of agents, tokens and alert
// runbooks are refused; users and other system components are not; reads
// and pausing again are not; resuming is in the forbidden zone.
func TestAutomationSwitch(t *testing.T) {
	b, _ := newPolicy(t, time.Date(2026, 11, 30, 12, 0, 0, 0, cst))
	ops := core.TemplateStatements(core.TemplateAdmin)
	tok := tokenWith(ops...)
	agent := core.Principal{Kind: core.PrincipalAgent, ID: "a", Statements: ops}
	runbook := core.SystemPrincipal("alert/unit_down")
	reconciler := core.SystemPrincipal("reconciler")
	admin := core.Principal{Kind: core.PrincipalUser, ID: "u", Role: core.RoleAdmin}
	if _, changed, err := b.Automation.Set(context.Background(), true, tok, "test"); err != nil || !changed {
		t.Fatal(err)
	}
	for _, c := range []struct {
		p    core.Principal
		perm core.Permission
		want core.Effect
	}{
		{tok, core.PermUnitsControl, core.EffectDeny},
		{agent, core.PermUnitsStop, core.EffectDeny},
		{runbook, core.PermUnitsControl, core.EffectDeny},
		{tok, core.PermAlertsAck, core.EffectDeny},
		{tok, core.PermUnitsRead, core.EffectAllow},
		{agent, core.PermAutomationPause, core.EffectAllow},
		{reconciler, core.PermUnitsControl, core.EffectAllow},
		{admin, core.PermUnitsStop, core.EffectAllow},
		{admin, core.PermAutomationResume, core.EffectAllow},
		{tok, core.PermAutomationResume, core.EffectDeny},
		{agent, core.PermAutomationResume, core.EffectDeny},
	} {
		d, _ := b.Decide(context.Background(), ask(c.p, c.perm, proc))
		if d.Effect != c.want {
			t.Errorf("%s %s while paused: %s (%s)", c.p, c.perm, d.Effect, d.Reason)
		}
		if c.want == core.EffectDeny && c.perm != core.PermAutomationResume && d.ReasonCode != core.ReasonAutomationPaused {
			t.Errorf("%s %s: reason code %q", c.p, c.perm, d.ReasonCode)
		}
	}
	// A gate (the route check of a job) leaves the switch to the job.
	r := ask(tok, core.PermUnitsControl, proc)
	r.Gate = true
	if d, _ := b.Decide(context.Background(), r); d.Effect != core.EffectAllow {
		t.Fatalf("gate %+v", d)
	}
	// Recheck (approving a ticket) sees the switch.
	if ref := b.Recheck(context.Background(), ask(agent, core.PermUnitsStop, proc)); ref == nil || ref.Code != core.ReasonAutomationPaused {
		t.Fatalf("recheck %+v", ref)
	}
}

// TestForbiddenZoneFixed: every forbidden-zone permission is refused to
// every principal but a user, even if a statement (bypassing validation)
// names it, and Validate refuses to grant it.
func TestForbiddenZoneFixed(t *testing.T) {
	b, _ := newPolicy(t, time.Date(2026, 11, 30, 12, 0, 0, 0, cst))
	want := []core.Permission{core.PermTokensManage, core.PermPolicyManage, core.PermAutomationResume, core.PermApprovalsDecide}
	for _, p := range want {
		if !p.Forbidden() {
			t.Fatalf("%s is not in the forbidden zone", p)
		}
		st := core.Statement{Permissions: []core.Permission{p}, Resources: all, Effect: core.EffectAllow}
		if err := st.Validate(); !core.IsCode(err, core.CodeInvalidArgument) {
			t.Errorf("%s can be granted: %v", p, err)
		}
		for _, who := range []core.Principal{tokenWith(st), {Kind: core.PrincipalAgent, ID: "a", Statements: []core.Statement{st}},
			core.SystemPrincipal("alert/x"), core.SystemPrincipal("reconciler")} {
			d, _ := b.Decide(context.Background(), ask(who, p))
			if d.Effect != core.EffectDeny || d.ReasonCode != core.ReasonForbiddenZone {
				t.Errorf("%s %s: %+v", who, p, d)
			}
		}
		if d, _ := b.Decide(context.Background(), ask(core.Principal{Kind: core.PrincipalUser, ID: "u", Role: core.RoleAdmin}, p)); d.Effect != core.EffectAllow {
			t.Errorf("admin %s: %+v", p, d)
		}
	}
	if core.PermAutomationPause.Forbidden() {
		t.Fatal("automation:pause must be grantable")
	}
}

// TestExplainMatchesDecide: the explanation's decision is the decision,
// for a spread of requests; budgets show what is left.
func TestExplainMatchesDecide(t *testing.T) {
	b, _ := newPolicy(t, time.Date(2026, 11, 30, 23, 30, 0, 0, cst))
	p := tokenWith(aiOps()...)
	for _, perm := range core.AllPermissions {
		for _, tg := range [][]core.UnitID{nil, {proc}, {proc, docker, sysd}} {
			for _, dry := range []bool{false, true} {
				req := ask(p, perm, tg...)
				req.DryRun = dry
				d, _ := b.Decide(context.Background(), req)
				x, _ := b.Explain(context.Background(), req)
				if x.Decision.Effect != d.Effect || x.Decision.ReasonCode != d.ReasonCode || x.Decision.Reason != d.Reason {
					t.Errorf("%s %v: explain %+v, decide %+v", perm, tg, x.Decision, d)
				}
				if len(x.Steps) == 0 {
					t.Errorf("%s: no steps", perm)
				}
			}
		}
	}
	charge(t, b, ask(p, core.PermUnitsControl, proc))
	x, _ := b.Explain(context.Background(), ask(p, core.PermUnitsControl, proc))
	u := x.Statements[1].Usage
	if u == nil || u.Used != 1 || u.Remaining == nil || *u.Remaining != 9 || len(u.Cooling) != 1 {
		t.Fatalf("usage %+v", u)
	}
	if x.Decision.ReasonCode != core.ReasonCooldown {
		t.Fatalf("cooldown not reported: %+v", x.Decision)
	}
	if got := b.StatementUsage(p); len(got) != 1 || got[0].Index != 1 {
		t.Fatalf("statement usage %+v", got)
	}
}
