package jobs

import (
	"context"
	"strings"
	"testing"

	"github.com/Aimang2002/elysian/internal/core"
)

// TestSideEffectsNeedTheirPermissions (SPEC-0014 supplement): an apply
// that enables, disables or starts a unit and a delete that stops one
// need what those actions need on their own.
func TestSideEffectsNeedTheirPermissions(t *testing.T) {
	f := setup(t)
	all := core.Resources{All: true}
	read := core.Statement{Permissions: []core.Permission{core.PermUnitsRead, core.PermJobsRead}, Resources: all, Effect: core.EffectAllow}
	token := func(extra ...core.Statement) context.Context {
		return core.WithPrincipal(context.Background(), core.Principal{Kind: core.PrincipalToken, ID: "t", Statements: append([]core.Statement{read}, extra...)})
	}
	allow := func(perms ...core.Permission) context.Context {
		return token(core.Statement{Permissions: perms, Resources: all, Effect: core.EffectAllow})
	}
	edit := allow(core.PermUnitsEdit)
	editStop := allow(core.PermUnitsEdit, core.PermUnitsStop)
	editAll := allow(core.PermUnitsEdit, core.PermUnitsStop, core.PermUnitsControl)
	del := allow(core.PermUnitsDelete)

	off := false
	unit := func(name string, enabled bool, autoRepair *bool) core.JobRequest {
		u := core.Unit{Metadata: core.Metadata{Name: name}, Spec: core.Spec{Provider: "mem", Enabled: enabled, AutoRepair: autoRepair}}
		return core.JobRequest{Action: core.ActionApply, Spec: &u, Reason: "t"}
	}
	target := func(a core.Action, name string) core.JobRequest {
		return core.JobRequest{Action: a, Targets: []core.UnitID{{Node: "local", Provider: "mem", Name: name}}, Reason: "t"}
	}
	denied := func(what string, ctx context.Context, req core.JobRequest, perm core.Permission) {
		t.Helper()
		j, err := f.engine.Submit(ctx, req)
		if !core.IsCode(err, core.CodePolicyDenied) || j == nil || !strings.Contains(j.Decision.Reason, string(perm)) {
			t.Fatalf("%s: want policy_denied naming %s, got %+v %v", what, perm, j, err)
		}
	}
	ok := func(what string, ctx context.Context, req core.JobRequest) {
		t.Helper()
		j, err := f.engine.Submit(ctx, req)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if j = f.wait(j.ID); j.State != core.JobSucceeded {
			t.Fatalf("%s: %+v", what, j)
		}
		if req.Action == core.ActionApply {
			f.units.Upsert(*req.Spec)
		}
	}
	enabled := func(name string) bool {
		t.Helper()
		u, err := f.specs.Get(context.Background(), name)
		if err != nil {
			t.Fatal(err)
		}
		return u.Spec.Enabled
	}

	// Creating: enabled needs what enable needs; enabled with auto repair
	// (started at once) needs what start needs too.
	denied("create enabled with units:edit", edit, unit("a", true, &off), core.PermUnitsStop)
	ok("create disabled with units:edit", edit, unit("a", false, nil))
	denied("create and start without units:control", editStop, unit("b", true, nil), core.PermUnitsControl)
	ok("create enabled without auto repair", editStop, unit("b", true, &off))
	ok("create and start with all three", editAll, unit("c", true, nil))

	// Changing spec.enabled needs what enable and disable need.
	denied("enable by PUT with units:edit", edit, unit("a", true, nil), core.PermUnitsStop)
	if enabled("a") {
		t.Fatal("a refused PUT changed spec.enabled")
	}
	ok("enable by PUT with units:edit and units:stop", editStop, unit("a", true, nil))
	ok("PUT leaving spec.enabled alone with units:edit", edit, unit("a", true, nil))
	denied("disable by PUT with units:edit", edit, unit("a", false, nil), core.PermUnitsStop)

	// Turning auto repair on for a unit that should run but is stopped
	// starts it: what start needs.
	f.units.Observe(core.Observation{ID: core.UnitID{Node: "local", Provider: "mem", Name: "b"}, Phase: core.PhaseStopped})
	denied("auto repair on without units:control", editStop, unit("b", true, nil), core.PermUnitsControl)
	ok("auto repair on with units:control", editAll, unit("b", true, nil))

	// Deleting an active unit stops it: what stop needs. A stopped one
	// needs units:delete alone.
	ok("start c", allow(core.PermUnitsControl), target(core.ActionStart, "c"))
	denied("delete running with units:delete", del, target(core.ActionDelete, "c"), core.PermUnitsStop)
	if calls := f.mem.callList(); calls[len(calls)-1] == "stop c" {
		t.Fatal("a refused delete stopped the unit")
	}
	ask := token(core.Statement{Permissions: []core.Permission{core.PermUnitsDelete}, Resources: all, Effect: core.EffectAllow},
		core.Statement{Permissions: []core.Permission{core.PermUnitsStop}, Resources: all, Effect: core.EffectRequireApproval})
	if j, err := f.engine.Submit(ask, target(core.ActionDelete, "c")); err != nil || j.State != core.JobPendingApproval {
		t.Fatalf("delete running with units:stop to approve: %+v %v", j, err)
	}
	f.units.Observe(core.Observation{ID: core.UnitID{Node: "local", Provider: "mem", Name: "a"}, Phase: core.PhaseStopped})
	ok("delete stopped with units:delete", del, target(core.ActionDelete, "a"))
	ok("start b", allow(core.PermUnitsControl), target(core.ActionStart, "b"))
	ok("delete running with units:delete and units:stop", allow(core.PermUnitsDelete, core.PermUnitsStop), target(core.ActionDelete, "b"))
}
