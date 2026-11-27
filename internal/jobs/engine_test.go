package jobs

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/events"
	"github.com/Aimang2002/operations/internal/policy"
	"github.com/Aimang2002/operations/internal/registry"
	"github.com/Aimang2002/operations/internal/store/specfs"
	"github.com/Aimang2002/operations/internal/store/sqlite"
)

// memProvider is an in-memory provider that records calls.
type memProvider struct {
	mu     sync.Mutex
	phase  map[core.UnitID]core.Phase
	calls  []string
	gate   chan struct{} // when set, Start blocks until it is closed
	starts int
	fail   map[string]bool // units whose Start fails
}

func newMem() *memProvider { return &memProvider{phase: map[core.UnitID]core.Phase{}} }

func (m *memProvider) Kind() string                { return "mem" }
func (m *memProvider) Validate(core.RawSpec) error { return nil }
func (m *memProvider) Schema() core.JSONSchema     { return nil }
func (m *memProvider) Defaults() core.ProviderDefaults {
	return core.ProviderDefaults{AutoRepair: true}
}
func (m *memProvider) Observe(_ context.Context, r core.Ref) (core.Observation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ph, ok := m.phase[r.ID]
	if !ok {
		ph = core.PhaseStopped
	}
	return core.Observation{ID: r.ID, Phase: ph}, nil
}
func (m *memProvider) Start(_ context.Context, r core.Ref, _ core.StartOptions) error {
	m.mu.Lock()
	gate := m.gate
	m.mu.Unlock()
	if gate != nil {
		<-gate
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, "start "+r.ID.Name)
	if m.fail[r.ID.Name] {
		return errors.New("spawn failed")
	}
	m.phase[r.ID] = core.PhaseRunning
	m.starts++
	return nil
}
func (m *memProvider) Stop(_ context.Context, r core.Ref, _ core.StopOptions) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, "stop "+r.ID.Name)
	m.phase[r.ID] = core.PhaseStopped
	return nil
}
func (m *memProvider) callList() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.calls...)
}

type fixture struct {
	t      *testing.T
	mem    *memProvider
	units  *registry.Units
	store  *sqlite.Store
	specs  *specfs.Store
	engine *Engine
}

func setup(t *testing.T) *fixture { return setupWith(t, policy.Builtin{}) }

func setupWith(t *testing.T, pol core.Policy) *fixture {
	t.Helper()
	store, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "ops.db"), core.SystemClock{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	providers := core.NewRegistry[core.Provider]("provider")
	mem := newMem()
	_ = providers.Register("mem", mem)
	bus := events.NewBus(core.SystemClock{}, 0, nil)
	units := registry.NewUnits(registry.Options{Node: "local", Providers: providers, Bus: bus, Intents: store, Clock: core.SystemClock{}}, nil)
	specs, err := specfs.Open(specfs.Options{Dir: filepath.Join(t.TempDir(), "units.d")})
	if err != nil {
		t.Fatal(err)
	}
	engine := New(Options{Units: units, Providers: providers, Policy: pol, Store: store, Specs: specs, Bus: bus, Clock: core.SystemClock{},
		StepTimeout: 5 * time.Second, HealthyWaitTimeout: 2 * time.Second})
	t.Cleanup(func() { engine.Close(5 * time.Second) })
	return &fixture{t: t, mem: mem, units: units, store: store, specs: specs, engine: engine}
}

func (f *fixture) add(name string, deps ...string) core.UnitID {
	u := core.Unit{APIVersion: core.APIVersion, Kind: core.KindUnit, Metadata: core.Metadata{Name: name},
		Spec: core.Spec{Provider: "mem", Enabled: true}}
	for _, d := range deps {
		u.Spec.DependsOn = append(u.Spec.DependsOn, core.Dependency{Unit: d})
	}
	id, _ := f.units.Upsert(u)
	return id
}

var admin = core.Principal{Kind: core.PrincipalUser, ID: "u1", Name: "admin", Role: core.RoleAdmin}

func asAdmin() context.Context { return core.WithPrincipal(context.Background(), admin) }

func (f *fixture) wait(id string) *core.Job {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		j, err := f.engine.Get(context.Background(), id)
		if err == nil && j.State.Terminal() {
			return j
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.t.Fatalf("job %s did not finish", id)
	return nil
}

func TestStartStopAndIntent(t *testing.T) {
	f := setup(t)
	id := f.add("svc")
	j, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{id}, Reason: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if j = f.wait(j.ID); j.State != core.JobSucceeded || j.Steps[0].State != core.StepSucceeded {
		t.Fatalf("job %+v", j)
	}
	if v, _ := f.units.Get(id); v.Status.Intent != core.IntentRunning || v.Status.Phase != core.PhaseRunning || v.Status.Sync != core.SyncOK {
		t.Fatalf("status %+v", v.Status)
	}
	j, _ = f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStop, Targets: []core.UnitID{id}, Reason: "maintenance"})
	f.wait(j.ID)
	// A manually stopped enabled unit is held, not drifted.
	if v, _ := f.units.Get(id); v.Status.Sync != core.SyncHeld || v.Status.Intent != core.IntentStopped {
		t.Fatalf("status after stop %+v", v.Status)
	}
	audit, _ := f.store.ListAudit(context.Background(), core.AuditQuery{PrincipalID: "u1"})
	if len(audit) < 4 || audit[0].Reason != "maintenance" || audit[0].Principal.Name != "admin" || audit[0].Decision != core.EffectAllow {
		t.Fatalf("audit %+v", audit)
	}
}

func TestDryRunReturnsPlanWithoutExecuting(t *testing.T) {
	f := setup(t)
	a := f.add("a")
	b := f.add("b", "a")
	j, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{b, a}, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if j.State != core.JobPlanned || len(j.Plan.Layers) != 2 || j.Plan.Layers[0][0].Unit != a || j.Plan.Layers[1][0].Unit != b ||
		j.Plan.Layers[1][0].WaitFor[0].Unit != "a" || j.Plan.Risk != core.RiskR2 || j.Decision.Effect != core.EffectAllow {
		t.Fatalf("plan %+v decision %+v", j.Plan, j.Decision)
	}
	time.Sleep(100 * time.Millisecond)
	if calls := f.mem.callList(); len(calls) != 0 {
		t.Fatalf("dry run executed %v", calls)
	}
	if _, err := f.engine.Get(context.Background(), j.ID); !core.IsCode(err, core.CodeNotFound) {
		t.Fatalf("dry run was persisted: %v", err)
	}
	if v, _ := f.units.Get(a); v.Status.Intent != core.IntentRunning || v.Status.Phase != core.PhaseUnknown {
		t.Fatalf("dry run changed state %+v", v.Status)
	}
}

func TestIdempotencyKeyExecutesOnce(t *testing.T) {
	f := setup(t)
	id := f.add("svc")
	req := core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{id}, IdempotencyKey: "k-1"}
	j1, err := f.engine.Submit(asAdmin(), req)
	if err != nil {
		t.Fatal(err)
	}
	f.wait(j1.ID)
	j2, err := f.engine.Submit(asAdmin(), req)
	if err != nil {
		t.Fatal(err)
	}
	if j2.ID != j1.ID {
		t.Fatalf("second submission created job %s, want %s", j2.ID, j1.ID)
	}
	f.mem.mu.Lock()
	starts := f.mem.starts
	f.mem.mu.Unlock()
	if starts != 1 {
		t.Fatalf("provider started %d times", starts)
	}
	other := f.add("other")
	_, err = f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{other}, IdempotencyKey: "k-1"})
	if !core.IsCode(err, core.CodeIdempotencyMismatch) {
		t.Fatalf("key reuse for a different request: %v", err)
	}
	// Keys are per principal.
	tok := core.Principal{Kind: core.PrincipalToken, ID: "t", Scopes: []core.Scope{core.ScopeOperate}}
	j3, err := f.engine.Submit(core.WithPrincipal(context.Background(), tok), req)
	if err != nil || j3.ID == j1.ID {
		t.Fatalf("other principal: %v %v", j3, err)
	}
}

func TestOneJobPerUnit(t *testing.T) {
	f := setup(t)
	id := f.add("svc")
	gate := make(chan struct{})
	f.mem.mu.Lock()
	f.mem.gate = gate
	f.mem.mu.Unlock()
	j1, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{id}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStop, Targets: []core.UnitID{id}, IdempotencyKey: "busy-key"})
	if !core.IsCode(err, core.CodeUnitBusy) {
		t.Fatalf("second job on a busy unit: %v", err)
	}
	close(gate)
	f.wait(j1.ID)
	// The rejected submission did not burn its idempotency key.
	j2, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStop, Targets: []core.UnitID{id}, IdempotencyKey: "busy-key"})
	if err != nil {
		t.Fatal(err)
	}
	if j2 = f.wait(j2.ID); j2.State != core.JobSucceeded {
		t.Fatalf("job %+v", j2)
	}
}

func TestBatchFollowsDependencyOrder(t *testing.T) {
	f := setup(t)
	db := f.add("db")
	api := f.add("api", "db")
	web := f.add("web", "api")
	j, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{web, api, db}})
	if err != nil {
		t.Fatal(err)
	}
	if j = f.wait(j.ID); j.State != core.JobSucceeded {
		t.Fatalf("job %+v", j)
	}
	calls := f.mem.callList()
	if len(calls) != 3 || calls[0] != "start db" || calls[1] != "start api" || calls[2] != "start web" {
		t.Fatalf("start order %v", calls)
	}
	j, _ = f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStop, Targets: []core.UnitID{db, api, web}})
	f.wait(j.ID)
	calls = f.mem.callList()[3:]
	if calls[0] != "stop web" || calls[1] != "stop api" || calls[2] != "stop db" {
		t.Fatalf("stop order %v", calls)
	}
}

func TestCycleRejected(t *testing.T) {
	f := setup(t)
	a := f.add("a", "b")
	b := f.add("b", "a")
	_, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{a, b}})
	if !core.IsCode(err, core.CodeDependencyCycle) {
		t.Fatalf("cycle: %v", err)
	}
}

func TestPolicyIsConsulted(t *testing.T) {
	f := setup(t)
	id := f.add("svc")
	if _, err := f.engine.Submit(context.Background(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{id}}); !core.IsCode(err, core.CodeUnauthenticated) {
		t.Fatalf("no principal: %v", err)
	}
	reader := core.Principal{Kind: core.PrincipalToken, ID: "ro", Scopes: []core.Scope{core.ScopeRead}}
	j, err := f.engine.Submit(core.WithPrincipal(context.Background(), reader), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{id}, Reason: "try"})
	if !core.IsCode(err, core.CodePolicyDenied) || j == nil || j.State != core.JobRejected {
		t.Fatalf("read-only token: %+v %v", j, err)
	}
	if calls := f.mem.callList(); len(calls) != 0 {
		t.Fatalf("denied job executed %v", calls)
	}
	stored, err := f.engine.Get(context.Background(), j.ID)
	if err != nil || stored.State != core.JobRejected {
		t.Fatalf("rejected job not recorded: %+v %v", stored, err)
	}
	audit, _ := f.store.ListAudit(context.Background(), core.AuditQuery{PrincipalID: "ro"})
	if len(audit) != 1 || audit[0].Decision != core.EffectDeny || audit[0].Reason != "try" {
		t.Fatalf("audit %+v", audit)
	}
	if _, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: "unit.explode", Targets: []core.UnitID{id}}); !core.IsCode(err, core.CodeInvalidArgument) {
		t.Fatalf("unknown action: %v", err)
	}
	missing := core.UnitID{Node: "local", Provider: "mem", Name: "missing"}
	if _, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{missing}}); !core.IsCode(err, core.CodeNotFound) {
		t.Fatalf("unknown unit: %v", err)
	}
}

func TestRecoverMarksInterruptedJobs(t *testing.T) {
	f := setup(t)
	id := f.add("svc")
	j := &core.Job{ID: "j_old", Action: core.ActionStart, Targets: []core.UnitID{id}, Principal: admin, State: core.JobRunning,
		CreatedAt: time.Now(), Steps: []core.JobStep{{Unit: id, Action: core.ActionStart, State: core.StepRunning}}}
	_ = f.store.SaveJob(context.Background(), j)
	if err := f.engine.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _ := f.engine.Get(context.Background(), "j_old")
	if got.State != core.JobFailed || got.Error == nil || got.Steps[0].State != core.StepSkipped {
		t.Fatalf("recovered %+v", got)
	}
}

func TestApplyAndDelete(t *testing.T) {
	f := setup(t)
	spec := core.Unit{Metadata: core.Metadata{Name: "new"}, Spec: core.Spec{Provider: "mem", Protected: true}}
	dry, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionApply, Spec: &spec, DryRun: true})
	if err != nil || dry.State != core.JobPlanned || dry.Targets[0].String() != "local/mem/new" || dry.Plan.Risk != core.RiskR3 {
		t.Fatalf("dry apply %+v %v", dry, err)
	}
	if _, err := f.specs.Get(context.Background(), "new"); !core.IsCode(err, core.CodeNotFound) {
		t.Fatal("dry run wrote the spec")
	}
	j, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionApply, Spec: &spec, Reason: "create"})
	if err != nil {
		t.Fatal(err)
	}
	if j = f.wait(j.ID); j.State != core.JobSucceeded || j.Spec == nil {
		t.Fatalf("apply %+v", j)
	}
	if u, err := f.specs.Get(context.Background(), "new"); err != nil || !u.Spec.Protected {
		t.Fatalf("spec not written: %+v %v", u, err)
	}
	bad := core.Unit{Metadata: core.Metadata{Name: "Bad Name"}, Spec: core.Spec{Provider: "mem"}}
	if _, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionApply, Spec: &bad}); !core.IsCode(err, core.CodeValidationFailed) {
		t.Fatalf("invalid spec: %v", err)
	}
	// An operator token cannot create units (R3).
	op := core.Principal{Kind: core.PrincipalToken, ID: "op", Scopes: []core.Scope{core.ScopeOperate}}
	if _, err := f.engine.Submit(core.WithPrincipal(context.Background(), op), core.JobRequest{Action: core.ActionApply, Spec: &spec}); !core.IsCode(err, core.CodePolicyDenied) {
		t.Fatalf("operate scope apply: %v", err)
	}

	// Delete stops first, then removes the spec.
	id, _ := f.units.Upsert(spec)
	sj, _ := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{id}})
	f.wait(sj.ID)
	dj, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionDelete, Targets: []core.UnitID{id}, Reason: "cleanup"})
	if err != nil {
		t.Fatal(err)
	}
	if dj = f.wait(dj.ID); dj.State != core.JobSucceeded {
		t.Fatalf("delete %+v", dj)
	}
	calls := f.mem.callList()
	if calls[len(calls)-1] != "stop new" {
		t.Fatalf("not stopped before delete: %v", calls)
	}
	if _, err := f.specs.Get(context.Background(), "new"); !core.IsCode(err, core.CodeNotFound) {
		t.Fatal("spec not removed")
	}
	if _, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionDelete, Targets: []core.UnitID{id}}); !core.IsCode(err, core.CodeNotFound) {
		t.Fatalf("delete of a missing spec: %v", err)
	}
}

func TestRegisterExecutor(t *testing.T) {
	f := setup(t)
	id := f.add("svc")
	var got core.UnitID
	if err := f.engine.RegisterExecutor("unit.custom", func(_ context.Context, v registry.View, _ core.PlanStep) error {
		got = v.ID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.engine.RegisterExecutor(core.ActionApply, nil); !core.IsCode(err, core.CodeAlreadyExists) {
		t.Fatalf("duplicate executor: %v", err)
	}
	j, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: "unit.custom", Targets: []core.UnitID{id}})
	if err != nil {
		t.Fatal(err)
	}
	if j = f.wait(j.ID); j.State != core.JobSucceeded || got != id {
		t.Fatalf("custom executor: %+v %v", j, got)
	}
}

func stepOf(j *core.Job, name string) core.JobStep {
	for _, s := range j.Steps {
		if s.Unit.Name == name {
			return s
		}
	}
	return core.JobStep{}
}

func TestBatchPartialFailureSkipsDependents(t *testing.T) {
	f := setup(t)
	f.mem.fail = map[string]bool{"db": true}
	db := f.add("db")
	api := f.add("api", "db")
	web := f.add("web", "api")
	solo := f.add("solo")
	j, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{web, api, db, solo}, SkipSatisfied: true})
	if err != nil {
		t.Fatal(err)
	}
	j = f.wait(j.ID)
	if j.State != core.JobFailed || j.Summary == nil || *j.Summary != (core.JobSummary{Succeeded: 1, Failed: 1, Skipped: 2}) {
		t.Fatalf("job %s summary %+v", j.State, j.Summary)
	}
	if s := stepOf(j, "db"); s.State != core.StepFailed || s.Error == "" {
		t.Fatalf("db %+v", s)
	}
	if s := stepOf(j, "api"); s.State != core.StepSkipped || s.SkipCode != core.SkipDependencyFailed || s.SkipParams["unit"] != "db" {
		t.Fatalf("api %+v", s)
	}
	if s := stepOf(j, "web"); s.State != core.StepSkipped || s.SkipParams["unit"] != "api" {
		t.Fatalf("web (transitive) %+v", s)
	}
	if s := stepOf(j, "solo"); s.State != core.StepSucceeded {
		t.Fatalf("independent unit did not continue: %+v", s)
	}
	for _, c := range f.mem.callList() {
		if c == "start api" || c == "start web" {
			t.Fatalf("dependent was started: %v", f.mem.callList())
		}
	}
}

func TestBatchPlanSkipsSatisfiedUnits(t *testing.T) {
	f := setup(t)
	a := f.add("a")
	b := f.add("b")
	j, _ := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{a}})
	f.wait(j.ID)
	dry, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{a, b}, SkipSatisfied: true, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if s := stepOf(dry, "a"); s.State != core.StepSkipped || s.SkipCode != core.SkipAlreadyRunning {
		t.Fatalf("a %+v", s)
	}
	if s := stepOf(dry, "b"); s.State != core.StepPending {
		t.Fatalf("b %+v", s)
	}
	// An unobserved unit (phase unknown) is never pre-skipped; once seen
	// stopped, a stop of it is.
	f.units.Observe(core.Observation{ID: b, Phase: core.PhaseStopped})
	stop, _ := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStop, Targets: []core.UnitID{a, b}, SkipSatisfied: true, DryRun: true})
	if s := stepOf(stop, "b"); s.SkipCode != core.SkipAlreadyStopped {
		t.Fatalf("stop b %+v", s)
	}
	// Without SkipSatisfied (single-unit actions) nothing is pre-skipped.
	plain, _ := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{a}, DryRun: true})
	if s := stepOf(plain, "a"); s.State != core.StepPending {
		t.Fatalf("plain %+v", s)
	}
}

func TestStopSkipsDependencyOfFailedDependent(t *testing.T) {
	f := setup(t)
	db := f.add("db")
	api := f.add("api", "db")
	j, _ := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{db, api}})
	f.wait(j.ID)
	dry, _ := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStop, Targets: []core.UnitID{db, api}, DryRun: true})
	if got := dry.Plan.Layers[1][0].BlockedBy; len(got) != 1 || got[0] != "api" {
		t.Fatalf("stop blockers %+v", dry.Plan.Layers)
	}
}

func TestBootStartIsABatchOfStarts(t *testing.T) {
	f := setup(t)
	db := f.add("db")
	api := f.add("api", "db")
	sys := core.WithPrincipal(context.Background(), core.SystemPrincipal("boot"))
	j, err := f.engine.Submit(sys, core.JobRequest{Action: core.ActionBootStart, Targets: []core.UnitID{api, db}, SkipSatisfied: true,
		ReasonCode: core.ReasonBoot, ReasonParams: map[string]string{"session": "b1"}})
	if err != nil {
		t.Fatal(err)
	}
	j = f.wait(j.ID)
	if j.State != core.JobSucceeded || j.Action != core.ActionBootStart || len(j.Plan.Layers) != 2 || j.Steps[0].Action != core.ActionStart {
		t.Fatalf("boot job %+v", j)
	}
	if calls := f.mem.callList(); len(calls) != 2 || calls[0] != "start db" {
		t.Fatalf("order %v", calls)
	}
}

// TestObjectJobsRunEveryStep: a discovered.* job has one step per object;
// a failing step records its code and does not stop the others; the audit
// lists the objects and, for adopt, every spec written.
func TestObjectJobsRunEveryStep(t *testing.T) {
	f := setup(t)
	var mu sync.Mutex
	seen := map[string]int{}
	gate := make(chan struct{})
	if err := f.engine.RegisterObjectExecutor(core.ActionIgnore, func(_ context.Context, it core.JobItem) error {
		<-gate
		mu.Lock()
		seen[it.Object.Name]++
		mu.Unlock()
		if it.Object.Name == "gone" {
			return &core.StepError{Code: core.StepErrNotFound, Msg: "gone does not exist"}
		}
		if it.Object.Name == "odd" {
			return errors.New("boom")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.engine.RegisterObjectExecutor(core.ActionStart, nil); err == nil {
		t.Fatal("a unit action registered as an object action")
	}
	items := []core.JobItem{{Object: core.ObjectRef{Provider: "docker", Name: "A"}},
		{Object: core.ObjectRef{Provider: "docker", Name: "gone"}}, {Object: core.ObjectRef{Provider: "docker", Name: "odd"}}}
	if _, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionIgnore, Items: append(items, items[0])}); !core.IsCode(err, core.CodeInvalidArgument) {
		t.Fatalf("duplicate object: %v", err)
	}
	plan, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionIgnore, Items: items, DryRun: true})
	if err != nil || plan.State != core.JobPlanned || len(plan.Steps) != 3 || plan.Steps[0].Object.Name != "A" || len(plan.Targets) != 0 {
		t.Fatalf("plan %+v %v", plan, err)
	}
	j, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionIgnore, Items: items, Reason: "noise"})
	if err != nil {
		t.Fatal(err)
	}
	// The objects are locked while the job runs.
	if _, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionIgnore, Items: items[:1]}); !core.IsCode(err, core.CodeUnitBusy) {
		t.Fatalf("second job on a locked object: %v", err)
	}
	close(gate)
	done := f.wait(j.ID)
	if done.State != core.JobFailed || done.Summary == nil || *done.Summary != (core.JobSummary{Succeeded: 1, Failed: 2}) {
		t.Fatalf("job %+v summary %+v", done.State, done.Summary)
	}
	codes := map[string]string{}
	for _, s := range done.Steps {
		codes[s.Object.Name] = string(s.State) + "/" + s.ErrorCode
	}
	if codes["A"] != "succeeded/" || codes["gone"] != "failed/not_found" || codes["odd"] != "failed/failed" {
		t.Fatalf("steps %v", codes)
	}
	if seen["A"] != 1 || seen["gone"] != 1 || seen["odd"] != 1 {
		t.Fatalf("executions %v", seen)
	}
	audit, _ := f.store.ListAudit(context.Background(), core.AuditQuery{JobID: j.ID})
	if len(audit) == 0 || audit[0].Details["objects"] == nil {
		t.Fatalf("audit %+v", audit)
	}

	// Adopt: targets are the units the steps would create; the audit has
	// every spec.
	if err := f.engine.RegisterObjectExecutor(core.ActionAdopt, func(context.Context, core.JobItem) error { return nil }); err != nil {
		t.Fatal(err)
	}
	spec := func(name string) *core.Unit {
		return &core.Unit{Metadata: core.Metadata{Name: name}, Spec: core.Spec{Provider: "mem"}}
	}
	aj, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionAdopt, Items: []core.JobItem{
		{Object: core.ObjectRef{Provider: "mem", Name: "Web"}, Spec: spec("web")},
		{Object: core.ObjectRef{Provider: "mem", Name: "Bad Name"}, Spec: spec("Bad Name")},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(aj.Targets) != 1 || aj.Targets[0].Name != "web" || aj.Steps[1].Spec.APIVersion != core.APIVersion {
		t.Fatalf("adopt job %+v", aj)
	}
	f.wait(aj.ID)
	audit, _ = f.store.ListAudit(context.Background(), core.AuditQuery{JobID: aj.ID})
	if len(audit) == 0 || audit[0].Details["specs_after"] == nil {
		t.Fatalf("adopt audit %+v", audit)
	}
}
