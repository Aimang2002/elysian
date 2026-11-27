package jobs

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/policy"
	"github.com/Aimang2002/operations/internal/registry"
)

func (f *fixture) phase(id core.UnitID, ph core.Phase) {
	f.mem.mu.Lock()
	f.mem.phase[id] = ph
	f.mem.mu.Unlock()
	f.units.Observe(core.Observation{ID: id, Phase: ph})
}

// layout is the plan as "name+added" per layer.
func layout(p *core.Plan) [][]string {
	var out [][]string
	for _, l := range p.Layers {
		var names []string
		for _, s := range l {
			n := s.Unit.Name
			if s.Added != "" {
				n += "+" + s.Added
			}
			names = append(names, n)
		}
		out = append(out, names)
	}
	return out
}

func warnings(p *core.Plan) []string {
	var out []string
	for _, w := range p.Warnings {
		out = append(out, w.Code+":"+w.Unit+"<"+w.For)
	}
	return out
}

// TestStartWithDependencies: the closure of dependencies that are not
// running is added in topological layers when asked, and reported
// otherwise; running dependencies are left alone (SPEC-0005 A2).
func TestStartWithDependencies(t *testing.T) {
	f := setup(t)
	c := f.add("c")
	b := f.add("b", "c")
	f.add("d")
	a := f.add("a", "b", "d", "ghost")
	f.phase(c, core.PhaseStopped)
	f.phase(b, core.PhaseStopped)
	f.phase(f.add("d"), core.PhaseRunning)
	f.phase(a, core.PhaseStopped)

	j, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{a}, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := layout(j.Plan); !reflect.DeepEqual(got, [][]string{{"a"}}) {
		t.Fatalf("without the flag: %v", got)
	}
	want := []string{"dependency_not_running:b<a", "dependency_missing:ghost<a", "dependency_not_running:c<b"}
	if got := warnings(j.Plan); !reflect.DeepEqual(got, want) {
		t.Fatalf("warnings %v, want %v", got, want)
	}

	j, err = f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{a}, WithDependencies: true, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := layout(j.Plan); !reflect.DeepEqual(got, [][]string{{"c+dependency"}, {"b+dependency"}, {"a"}}) {
		t.Fatalf("with dependencies: %v", got)
	}
	if got := warnings(j.Plan); !reflect.DeepEqual(got, []string{"dependency_missing:ghost<a"}) {
		t.Fatalf("warnings with dependencies %v", got)
	}

	// Executed: dependencies first; the job records the flag and the
	// added units among its targets.
	j, err = f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{a}, WithDependencies: true})
	if err != nil {
		t.Fatal(err)
	}
	j = f.wait(j.ID)
	if j.State != core.JobSucceeded || !j.WithDependencies || len(j.Targets) != 3 {
		t.Fatalf("job %+v", j)
	}
	if got := f.mem.callList(); !reflect.DeepEqual(got, []string{"start c", "start b", "start a"}) {
		t.Fatalf("calls %v", got)
	}

	// The flag belongs to start.
	if _, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStop, Targets: []core.UnitID{a}, WithDependencies: true}); !core.IsCode(err, core.CodeInvalidArgument) {
		t.Fatalf("with_dependencies on stop: %v", err)
	}
}

// TestStopWithDependents: running dependents (also indirect ones) are
// listed, and stopped first when asked.
func TestStopWithDependents(t *testing.T) {
	f := setup(t)
	a := f.add("a")
	b := f.add("b", "a")
	c := f.add("c", "b")
	d := f.add("d", "a")
	for _, id := range []core.UnitID{a, b, c} {
		f.phase(id, core.PhaseRunning)
	}
	f.phase(d, core.PhaseStopped)
	j, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStop, Targets: []core.UnitID{a}, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := layout(j.Plan); !reflect.DeepEqual(got, [][]string{{"a"}}) {
		t.Fatalf("without the flag: %v", got)
	}
	if got := warnings(j.Plan); !reflect.DeepEqual(got, []string{"dependent_running:b<a", "dependent_running:c<b"}) {
		t.Fatalf("warnings %v", got)
	}
	j, err = f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStop, Targets: []core.UnitID{a}, WithDependents: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := layout(j.Plan); !reflect.DeepEqual(got, [][]string{{"c+dependent"}, {"b+dependent"}, {"a"}}) {
		t.Fatalf("with dependents: %v", got)
	}
	if j = f.wait(j.ID); j.State != core.JobSucceeded {
		t.Fatalf("job %+v", j)
	}
	if got := f.mem.callList(); !reflect.DeepEqual(got, []string{"stop c", "stop b", "stop a"}) {
		t.Fatalf("calls %v", got)
	}
	if _, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{a}, WithDependents: true}); !core.IsCode(err, core.CodeInvalidArgument) {
		t.Fatalf("with_dependents on start: %v", err)
	}
}

// denyUnit denies any request that touches one unit.
type denyUnit struct{ name string }

func (denyUnit) Name() string { return "deny-unit" }
func (d denyUnit) Decide(_ context.Context, req core.PolicyRequest) (core.Decision, error) {
	for _, t := range req.Targets {
		if t.ID.Name == d.name {
			return core.Decision{Policy: "deny-unit", Effect: core.EffectDeny, Risk: req.Risk, Reason: "no access to " + d.name}, nil
		}
	}
	return policy.Builtin{}.Decide(context.Background(), req)
}

// TestAddedDependencyDenied: a dependency the principal may not start
// rejects the whole plan, naming it.
func TestAddedDependencyDenied(t *testing.T) {
	f := setupWith(t, denyUnit{name: "secret"})
	s := f.add("secret")
	a := f.add("a", "secret")
	f.phase(s, core.PhaseStopped)
	f.phase(a, core.PhaseStopped)
	j, err := f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{a}, WithDependencies: true})
	if !core.IsCode(err, core.CodePolicyDenied) || !strings.Contains(err.Error(), "secret") || j == nil || j.State != core.JobRejected {
		t.Fatalf("got %v %+v", err, j)
	}
	if calls := f.mem.callList(); len(calls) != 0 {
		t.Fatalf("calls %v", calls)
	}
	// Without the flag the dependency is only a warning; a is allowed.
	j, err = f.engine.Submit(asAdmin(), core.JobRequest{Action: core.ActionStart, Targets: []core.UnitID{a}})
	if err != nil || len(j.Plan.Warnings) != 1 {
		t.Fatalf("without the flag: %v %+v", err, j)
	}
}

// TestExpandNotStartable: a dependency the panel cannot start is a
// warning even with with_dependencies, not a step that can only fail.
func TestExpandNotStartable(t *testing.T) {
	view := func(name string, ph core.Phase, caps core.CapabilitySet, deps ...string) registry.View {
		v := registry.View{ID: core.UnitID{Node: "local", Provider: "systemd", Name: name}, Capabilities: caps}
		v.Unit.Metadata.Name = name
		for _, d := range deps {
			v.Unit.Spec.DependsOn = append(v.Unit.Spec.DependsOn, core.Dependency{Unit: d})
		}
		v.Status.Phase = ph
		return v
	}
	ro := view("ro", core.PhaseStopped, core.NewCapabilitySet(core.CapLogs))
	app := view("app", core.PhaseStopped, core.NewCapabilitySet(core.CapStart), "local/systemd/ro")
	added, w := Expand([]registry.View{ro, app}, core.ActionStart, map[string]registry.View{"app": app}, true, false)
	if len(added) != 0 || len(w) != 1 || w[0].Code != core.WarnDependencyNotStartable || w[0].Unit != "ro" {
		t.Fatalf("added %v warnings %+v", added, w)
	}
	if added, w := Expand([]registry.View{ro, app}, core.ActionRestart, map[string]registry.View{"app": app}, true, true); len(added)+len(w) != 0 {
		t.Fatal("restart expands nothing")
	}
}
