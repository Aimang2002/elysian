package jobs

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/events"
	"github.com/Aimang2002/elysian/internal/policy"
	"github.com/Aimang2002/elysian/internal/registry"
	"github.com/Aimang2002/elysian/internal/store/specfs"
	"github.com/Aimang2002/elysian/internal/store/sqlite"
)

// manualClock moves only when told to; tickers never fire (tests call
// ExpireApprovals).
type manualClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}
func (c *manualClock) add(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}
func (c *manualClock) AfterFunc(d time.Duration, f func()) core.Timer { return time.AfterFunc(d, f) }
func (c *manualClock) NewTicker(time.Duration) core.Ticker {
	return idle{ch: make(chan time.Time)}
}

type idle struct{ ch chan time.Time }

func (i idle) C() <-chan time.Time { return i.ch }
func (i idle) Stop()               {}

type approvalFixture struct {
	*fixture
	clock  *manualClock
	policy policy.Builtin
	sub    *events.Subscription
	quiet  func(time.Time) (time.Time, bool)
}

func setupApprovals(t *testing.T, mod func(*Options)) *approvalFixture {
	t.Helper()
	clk := &manualClock{now: time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)}
	store, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "ops.db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ledger, _ := policy.NewLedger(context.Background(), store, clk)
	sw, _ := policy.NewSwitch(context.Background(), store, clk)
	pol := policy.Builtin{Clock: clk, Usage: ledger, Automation: sw}
	providers := core.NewRegistry[core.Provider]("provider")
	mem := newMem()
	_ = providers.Register("mem", mem)
	bus := events.NewBus(clk, 0, nil)
	units := registry.NewUnits(registry.Options{Node: "local", Providers: providers, Bus: bus, Intents: store, Clock: clk}, nil)
	specs, err := specfs.Open(specfs.Options{Dir: filepath.Join(t.TempDir(), "units.d")})
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{Units: units, Providers: providers, Policy: pol, Store: store, Specs: specs, Bus: bus, Clock: clk,
		StepTimeout: 5 * time.Second, HealthyWaitTimeout: 2 * time.Second, Approvals: store, Paused: sw.Paused}
	if mod != nil {
		mod(&opts)
	}
	engine := New(opts)
	t.Cleanup(func() { engine.Close(5 * time.Second) })
	f := &approvalFixture{fixture: &fixture{t: t, mem: mem, units: units, store: store, specs: specs, engine: engine}, clock: clk, policy: pol,
		sub: bus.Subscribe("test", 100, events.TypeFilter(core.EventApprovalCreated, core.EventApprovalUpdated))}
	t.Cleanup(f.sub.Close)
	return f
}

// The agent of the tests: restart directly with a budget, stop only with
// a user's approval after a plan.
var agentStmts = []core.Statement{
	{Permissions: []core.Permission{core.PermUnitsRead, core.PermJobsRead}, Resources: core.Resources{All: true}, Effect: core.EffectAllow},
	{Permissions: []core.Permission{core.PermUnitsControl}, Resources: core.Resources{All: true}, Effect: core.EffectAllow,
		Conditions: &core.Conditions{MaxPerHour: 2}},
	{Permissions: []core.Permission{core.PermUnitsStop}, Resources: core.Resources{All: true}, Effect: core.EffectRequireApproval,
		Conditions: &core.Conditions{MaxPerHour: 5}},
}

var agent = core.Principal{Kind: core.PrincipalAgent, ID: "t_ai", Name: "claude-local", Statements: agentStmts}

func as(p core.Principal) context.Context { return core.WithPrincipal(context.Background(), p) }

func (f *approvalFixture) running(name string) core.UnitID {
	id := f.add(name)
	f.mem.mu.Lock()
	f.mem.phase[id] = core.PhaseRunning
	f.mem.mu.Unlock()
	f.units.Observe(core.Observation{ID: id, Phase: core.PhaseRunning})
	return id
}

// ask submits a stop as the agent: a pending job with a ticket.
func (f *approvalFixture) ask(id core.UnitID) (*core.Job, *core.Approval) {
	f.t.Helper()
	j, err := f.engine.Submit(as(agent), core.JobRequest{Action: core.ActionStop, Targets: []core.UnitID{id}, Reason: "it misbehaves"})
	if err != nil || j.State != core.JobPendingApproval || j.ApprovalID == "" {
		f.t.Fatalf("submit: %+v %v", j, err)
	}
	a, err := f.engine.GetApproval(context.Background(), j.ApprovalID)
	if err != nil {
		f.t.Fatal(err)
	}
	return j, a
}

func (f *approvalFixture) stopCalls() int {
	n := 0
	for _, c := range f.mem.callList() {
		if len(c) > 4 && c[:4] == "stop" {
			n++
		}
	}
	return n
}

// TestApprovalLifecycle: a require_approval request makes a pending job and
// a ticket with plan, statements and expiry (announced); tokens and
// agents cannot decide (forbidden_zone); a user's approval runs it; the
// budget was charged once, at submission.
func TestApprovalLifecycle(t *testing.T) {
	f := setupApprovals(t, nil)
	id := f.running("svc")
	j, a := f.ask(id)
	if a.State != core.ApprovalPending || a.PlanHash == "" || a.PlanHash != j.Plan.Hash || len(a.Statements) != 1 || a.Statements[0].Index != 2 ||
		!a.ExpiresAt.Equal(f.clock.Now().Add(core.DefaultApprovalExpiry)) || a.Reason != "it misbehaves" || a.Chain[0] != "agent:t_ai" {
		t.Fatalf("ticket %+v", a)
	}
	select {
	case ev := <-f.sub.C():
		if ev.Type != core.EventApprovalCreated || ev.Data["id"] != a.ID {
			t.Fatalf("event %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no approval.created")
	}
	if f.stopCalls() != 0 {
		t.Fatal("a pending job ran")
	}
	for _, p := range []core.Principal{agent, {Kind: core.PrincipalToken, ID: "t", Statements: core.TemplateStatements(core.TemplateAdmin)}, core.SystemPrincipal("alert/x")} {
		if _, err := f.engine.Approve(as(p), a.ID, ""); !core.IsCode(err, core.CodeForbiddenZone) {
			t.Fatalf("%s approved: %v", p, err)
		}
		if _, err := f.engine.Reject(as(p), a.ID, "no"); !core.IsCode(err, core.CodeForbiddenZone) {
			t.Fatalf("%s rejected: %v", p, err)
		}
	}
	got, err := f.engine.Approve(asAdmin(), a.ID, "go ahead")
	if err != nil || got.State != core.ApprovalApproved || got.DecidedBy == nil || got.DecidedBy.ID != admin.ID || got.Comment != "go ahead" {
		t.Fatalf("approve %+v %v", got, err)
	}
	if done := f.wait(j.ID); done.State != core.JobSucceeded || f.stopCalls() != 1 {
		t.Fatalf("job %s, stop calls %d", done.State, f.stopCalls())
	}
	if _, err := f.engine.Approve(asAdmin(), a.ID, ""); !core.IsCode(err, core.CodeConflict) {
		t.Fatalf("approved twice: %v", err)
	}
	// The budget was charged once (submission), not again on approval.
	u := f.policy.StatementUsage(agent)
	if len(u) != 2 || u[1].Index != 2 || u[1].Used != 1 {
		t.Fatalf("usage %+v", u)
	}
	// The audit has the ticket, the plan hash and the approver.
	entries, _ := f.store.ListAudit(context.Background(), core.AuditQuery{JobID: j.ID})
	var results []string
	for _, e := range entries {
		results = append(results, e.Result)
		if e.Result == "approved" && (e.Details["approved_by"] != admin.String() || e.Details["plan_hash"] != a.PlanHash || e.Details["approval_id"] != a.ID) {
			t.Fatalf("approved audit %+v", e.Details)
		}
	}
	if len(results) < 2 {
		t.Fatalf("audit %v", results)
	}
}

// TestRejectAndExpire: a rejected or expired ticket never runs; the
// requester learns why from its job.
func TestRejectAndExpire(t *testing.T) {
	f := setupApprovals(t, nil)
	id := f.running("svc")
	j, a := f.ask(id)
	got, err := f.engine.Reject(asAdmin(), a.ID, "not now")
	if err != nil || got.State != core.ApprovalRejected || got.ResultCode != core.ReasonApprovalRejected {
		t.Fatalf("reject %+v %v", got, err)
	}
	jj, _ := f.engine.Get(context.Background(), j.ID)
	if jj.State != core.JobRejected || jj.Error == nil || jj.Error.Details["reason_code"] != core.ReasonApprovalRejected {
		t.Fatalf("job %+v", jj)
	}
	// The reason is optional: a blank one rejects all the same.
	jb, ab := f.ask(id)
	got, err = f.engine.Reject(asAdmin(), ab.ID, " ")
	if err != nil || got.State != core.ApprovalRejected {
		t.Fatalf("reject without a reason %+v %v", got, err)
	}
	if jj, _ := f.engine.Get(context.Background(), jb.ID); jj.State != core.JobRejected || jj.Error == nil || strings.HasSuffix(jj.Error.Message, ": ") {
		t.Fatalf("job without a reason %+v", jj)
	}
	// Expiry: 30 minutes by default.
	j2, a2 := f.ask(id)
	f.clock.add(29 * time.Minute)
	f.engine.ExpireApprovals(context.Background())
	if x, _ := f.engine.GetApproval(context.Background(), a2.ID); x.State != core.ApprovalPending {
		t.Fatalf("expired early: %s", x.State)
	}
	f.clock.add(time.Minute)
	f.engine.ExpireApprovals(context.Background())
	if x, _ := f.engine.GetApproval(context.Background(), a2.ID); x.State != core.ApprovalExpired || x.ResultCode != core.ReasonApprovalExpired {
		t.Fatalf("not expired: %+v", x)
	}
	jj, _ = f.engine.Get(context.Background(), j2.ID)
	if jj.State != core.JobRejected || jj.Error.Details["reason_code"] != core.ReasonApprovalExpired {
		t.Fatalf("expired job %+v", jj)
	}
	if _, err := f.engine.Approve(asAdmin(), a2.ID, ""); !core.IsCode(err, core.CodeConflict) {
		t.Fatalf("approved an expired ticket: %v", err)
	}
	if f.stopCalls() != 0 {
		t.Fatal("something ran")
	}
}

// TestApproveRechecksThePlan: when the unit changed since the ticket, the
// approval invalidates it (plan_stale) and nothing runs.
func TestApproveRechecksThePlan(t *testing.T) {
	f := setupApprovals(t, nil)
	id := f.running("svc")
	j, a := f.ask(id)
	f.mem.mu.Lock()
	f.mem.phase[id] = core.PhaseStopped
	f.mem.mu.Unlock()
	f.units.Observe(core.Observation{ID: id, Phase: core.PhaseStopped})
	_, err := f.engine.Approve(asAdmin(), a.ID, "")
	if !core.IsCode(err, core.CodeConflict) || core.AsError(err).Details["reason_code"] != core.ReasonPlanStale {
		t.Fatalf("approve after a change: %v", err)
	}
	x, _ := f.engine.GetApproval(context.Background(), a.ID)
	jj, _ := f.engine.Get(context.Background(), j.ID)
	if x.State != core.ApprovalInvalidated || x.ResultCode != core.ReasonPlanStale || jj.State != core.JobRejected || f.stopCalls() != 0 {
		t.Fatalf("ticket %s/%s job %s calls %d", x.State, x.ResultCode, jj.State, f.stopCalls())
	}
}

// TestPausedTicketsCannotBeApproved: while automation is paused a ticket
// cannot be approved, but can be rejected.
func TestPausedTicketsCannotBeApproved(t *testing.T) {
	f := setupApprovals(t, nil)
	id := f.running("svc")
	_, a := f.ask(id)
	if _, _, err := f.policy.Automation.Set(context.Background(), true, admin, "stop everything"); err != nil {
		t.Fatal(err)
	}
	_, err := f.engine.Approve(asAdmin(), a.ID, "")
	if !core.IsCode(err, core.CodeConflict) || core.AsError(err).Details["reason_code"] != core.ReasonAutomationPaused {
		t.Fatalf("approved while paused: %v", err)
	}
	if x, _ := f.engine.GetApproval(context.Background(), a.ID); x.State != core.ApprovalPending {
		t.Fatalf("state %s", x.State)
	}
	// New agent requests are refused outright.
	if j, err := f.engine.Submit(as(agent), core.JobRequest{Action: core.ActionRestart, Targets: []core.UnitID{id}}); err == nil ||
		j.Decision.ReasonCode != core.ReasonAutomationPaused {
		t.Fatalf("agent restart while paused: %+v %v", j, err)
	}
	if got, err := f.engine.Reject(asAdmin(), a.ID, "paused anyway"); err != nil || got.State != core.ApprovalRejected {
		t.Fatalf("reject while paused %+v %v", got, err)
	}
}

// TestNightTickets: a ticket created in the quiet hours lives 8 hours and
// at least until the quiet hours end plus the ordinary expiry.
func TestNightTickets(t *testing.T) {
	var end time.Time
	f := setupApprovals(t, func(o *Options) {
		o.Quiet = func(t time.Time) (time.Time, bool) { return end, !end.IsZero() && t.Before(end) }
	})
	id := f.running("svc")
	// 23:30, quiet until 08:00: 8h would end at 07:30, before the morning
	// summary, so it lives until 08:30.
	end = f.clock.Now().Add(8*time.Hour + 30*time.Minute)
	_, a := f.ask(id)
	if !a.Night || !a.ExpiresAt.Equal(end.Add(core.DefaultApprovalExpiry)) {
		t.Fatalf("night ticket %v expires %s, want %s", a.Night, a.ExpiresAt, end.Add(core.DefaultApprovalExpiry))
	}
	// 01:00, quiet until 08:00: 8h (09:00) is later than 08:30.
	end = f.clock.Now().Add(7 * time.Hour)
	_, b := f.ask(f.running("svc2"))
	if !b.ExpiresAt.Equal(f.clock.Now().Add(core.DefaultNightApprovalExpiry)) {
		t.Fatalf("night ticket expires %s", b.ExpiresAt)
	}
}

// TestRequirePlan: with require_plan an execution needs the plan_id of the
// principal's own dry run, unchanged and at most 10 minutes old.
func TestRequirePlan(t *testing.T) {
	f := setupApprovals(t, nil)
	id := f.running("svc")
	p := core.Principal{Kind: core.PrincipalToken, ID: "t_plan", Statements: []core.Statement{
		{Permissions: []core.Permission{core.PermUnitsControl}, Resources: core.Resources{All: true}, Effect: core.EffectAllow,
			Conditions: &core.Conditions{RequirePlan: true}}}}
	other := p
	other.ID = "t_other"
	restart := func(who core.Principal, plan string, dry bool) (*core.Job, error) {
		return f.engine.Submit(as(who), core.JobRequest{Action: core.ActionRestart, Targets: []core.UnitID{id}, PlanID: plan, DryRun: dry})
	}
	if j, err := restart(p, "", false); err == nil || j.Decision.ReasonCode != core.ReasonPlanRequired {
		t.Fatalf("no plan: %v", err)
	}
	dry, err := restart(p, "", true)
	if err != nil || dry.Plan.ID == "" || dry.State != core.JobPlanned {
		t.Fatalf("dry run %+v %v", dry, err)
	}
	if j, err := restart(other, dry.Plan.ID, false); err == nil || j.Decision.ReasonCode != core.ReasonPlanRequired {
		t.Fatalf("someone else's plan: %v", err)
	}
	// The plan expires after 10 minutes.
	f.clock.add(core.PlanTTL)
	if j, err := restart(p, dry.Plan.ID, false); err == nil || j.Decision.ReasonCode != core.ReasonPlanRequired {
		t.Fatalf("expired plan: %v", err)
	}
	// The content changed: stale.
	dry, _ = restart(p, "", true)
	f.units.Observe(core.Observation{ID: id, Phase: core.PhaseStopped})
	if j, err := restart(p, dry.Plan.ID, false); err == nil || j.Decision.ReasonCode != core.ReasonPlanStale {
		t.Fatalf("stale plan: %v", err)
	}
	dry, _ = restart(p, "", true)
	j, err := restart(p, dry.Plan.ID, false)
	if err != nil || j.State != core.JobQueued || j.PlanID != dry.Plan.ID {
		t.Fatalf("valid plan %+v %v", j, err)
	}
	f.wait(j.ID)
}

// TestBatchApproval: a batch (planned with skipped steps) waits for
// approval and runs the same plan once approved.
func TestBatchApproval(t *testing.T) {
	f := setupApprovals(t, nil)
	a1, a2 := f.running("a"), f.add("b") // b is already stopped: skipped at planning
	f.units.Observe(core.Observation{ID: a2, Phase: core.PhaseStopped})
	j, err := f.engine.Submit(as(agent), core.JobRequest{Action: core.ActionStop, Targets: []core.UnitID{a1, a2}, SkipSatisfied: true})
	if err != nil || j.State != core.JobPendingApproval {
		t.Fatalf("batch %+v %v", j, err)
	}
	if _, err := f.engine.Approve(asAdmin(), j.ApprovalID, ""); err != nil {
		t.Fatalf("approve batch: %v", err)
	}
	done := f.wait(j.ID)
	if done.State != core.JobSucceeded || done.Summary == nil || done.Summary.Skipped != 1 || f.stopCalls() != 1 {
		t.Fatalf("batch job %+v calls %v", done, f.mem.callList())
	}
}
