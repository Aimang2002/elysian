package policy

import (
	"context"
	"strings"
	"testing"

	"github.com/Aimang2002/operations/internal/core"
)

// accessID is the access path unit of the tests (frpc, ADR-0013).
var accessID = core.UnitID{Node: "local", Provider: "systemd", Name: "frpc"}

// accessTargets marks the targets as access path units.
func accessTargets(ids ...core.UnitID) []core.PolicyTarget {
	out := targets(ids...)
	for i := range out {
		out[i].AccessPath, out[i].Protected = true, true
	}
	return out
}

// TestAccessPathMatrix is the ADR-0013 rule table: every level × every
// closing action × every kind of principal, plus restarting (always
// allowed) and non-access-path units (the level does not apply).
func TestAccessPathMatrix(t *testing.T) {
	admin := core.Principal{Kind: core.PrincipalUser, ID: "u", Role: core.RoleAdmin}
	local := admin
	local.Channel = core.ChannelLocal
	closer := tokenWith(allow([]core.Permission{core.PermUnitsRead, core.PermUnitsControl, core.PermUnitsStop,
		core.PermUnitsDelete, core.PermAccessPathClose}, all))
	// plain holds the admin template minus access_path:close: the most a
	// token may hold, but no permission to close the access path.
	adminPerms, _ := core.TemplatePermissions(core.TemplateAdmin)
	var plainPerms []core.Permission
	for _, perm := range adminPerms {
		if perm != core.PermAccessPathClose {
			plainPerms = append(plainPerms, perm)
		}
	}
	plain := tokenWith(allow(plainPerms, all))

	cases := []struct {
		name   string
		level  core.AccessPathLevel
		p      core.Principal
		action core.Action
		perm   core.Permission
		closes bool
		want   core.Effect
		reason string
	}{
		// locked refuses every close, whoever asks.
		{"locked admin stop", core.AccessPathLocked, admin, core.ActionStop, core.PermUnitsStop, true, core.EffectDeny, core.ReasonAccessPathLocked},
		{"locked local stop", core.AccessPathLocked, local, core.ActionStop, core.PermUnitsStop, true, core.EffectDeny, core.ReasonAccessPathLocked},
		{"locked token with close", core.AccessPathLocked, closer, core.ActionStop, core.PermUnitsStop, true, core.EffectDeny, core.ReasonAccessPathLocked},
		{"locked admin delete", core.AccessPathLocked, admin, core.ActionDelete, core.PermUnitsDelete, true, core.EffectDeny, core.ReasonAccessPathLocked},
		{"locked admin disable", core.AccessPathLocked, admin, core.ActionDisable, core.PermUnitsStop, true, core.EffectDeny, core.ReasonAccessPathLocked},
		{"locked admin apply dropping access_path", core.AccessPathLocked, admin, core.ActionApply, core.PermUnitsEdit, true, core.EffectDeny, core.ReasonAccessPathLocked},
		// locked still allows restarting and reading.
		{"locked restart", core.AccessPathLocked, admin, core.ActionRestart, core.PermUnitsControl, false, core.EffectAllow, ""},
		{"locked read", core.AccessPathLocked, admin, "units.read", core.PermUnitsRead, false, core.EffectAllow, ""},
		// confirm: an admin session may close; a token needs access_path:close.
		{"confirm admin stop", core.AccessPathConfirm, admin, core.ActionStop, core.PermUnitsStop, true, core.EffectAllow, ""},
		{"confirm local stop", core.AccessPathConfirm, local, core.ActionStop, core.PermUnitsStop, true, core.EffectAllow, ""},
		{"confirm admin delete", core.AccessPathConfirm, admin, core.ActionDelete, core.PermUnitsDelete, true, core.EffectAllow, ""},
		{"confirm token without close", core.AccessPathConfirm, plain, core.ActionStop, core.PermUnitsStop, true, core.EffectDeny, core.ReasonAccessPathNeedsPermission},
		{"confirm token with close", core.AccessPathConfirm, closer, core.ActionStop, core.PermUnitsStop, true, core.EffectAllow, ""},
		{"confirm token close, no stop", core.AccessPathConfirm,
			tokenWith(allow([]core.Permission{core.PermAccessPathClose}, all)), core.ActionStop, core.PermUnitsStop, true, core.EffectDeny,
			"no statement grants units:stop"},
		// off: the ordinary rules decide, the level adds nothing.
		{"off admin stop", core.AccessPathOff, admin, core.ActionStop, core.PermUnitsStop, true, core.EffectAllow, ""},
		{"off token without close", core.AccessPathOff, plain, core.ActionStop, core.PermUnitsStop, true, core.EffectAllow, ""},
		// A request that is not a close is never touched by the level.
		{"confirm restart", core.AccessPathConfirm, plain, core.ActionRestart, core.PermUnitsControl, false, core.EffectAllow, ""},
	}
	for _, c := range cases {
		d, err := Builtin{AccessPath: AccessPath(c.level)}.Decide(context.Background(), core.PolicyRequest{
			Principal: c.p, Action: c.action, Permission: c.perm, Risk: core.RiskR2,
			Targets: accessTargets(accessID), ClosesAccessPath: c.closes,
		})
		if err != nil || d.Effect != c.want {
			t.Errorf("%s: %+v %v, want %s", c.name, d, err, c.want)
			continue
		}
		if c.reason != "" && !strings.Contains(d.ReasonCode+" "+d.Reason, c.reason) {
			t.Errorf("%s: reason %q / code %q lacks %q", c.name, d.Reason, d.ReasonCode, c.reason)
		}
	}
	// The system principal is the manager's own automation, not a way
	// around the level: locked refuses it too.
	sys := core.SystemPrincipal("reconciler")
	d, _ := Builtin{AccessPath: AccessPath(core.AccessPathLocked)}.Decide(context.Background(), core.PolicyRequest{
		Principal: sys, Permission: core.PermUnitsStop, Targets: accessTargets(accessID), ClosesAccessPath: true})
	if d.Effect != core.EffectDeny || d.ReasonCode != core.ReasonAccessPathLocked {
		t.Fatalf("system principal at locked: %+v", d)
	}
}

// TestAccessPathDroppedByApply: an apply that drops access_path closes the
// channel too, so the level applies to it as well.
func TestAccessPathDroppedByApply(t *testing.T) {
	no := false
	if !core.ClosesAccessPath(core.ActionApply, &no) || core.ClosesAccessPath(core.ActionApply, nil) {
		t.Fatal("an apply dropping access_path must count as a close")
	}
	if core.ClosesAccessPath(core.ActionRestart, nil) || core.ClosesAccessPath(core.ActionStart, nil) {
		t.Fatal("start and restart must not close the access path")
	}
	for _, a := range []core.Action{core.ActionStop, core.ActionDisable, core.ActionDelete} {
		if !core.ClosesAccessPath(a, nil) {
			t.Fatalf("%s must close the access path", a)
		}
	}
}

// TestAccessPathIgnoresOtherUnits: the level only speaks about access path
// units; stopping an ordinary protected unit is unaffected at every level.
func TestAccessPathIgnoresOtherUnits(t *testing.T) {
	admin := core.Principal{Kind: core.PrincipalUser, ID: "u", Role: core.RoleAdmin}
	for _, level := range []core.AccessPathLevel{core.AccessPathLocked, core.AccessPathConfirm, core.AccessPathOff} {
		d, _ := Builtin{AccessPath: AccessPath(level)}.Decide(context.Background(), core.PolicyRequest{
			Principal: admin, Permission: core.PermUnitsStop, Targets: targets(proc), ClosesAccessPath: true})
		if d.Effect != core.EffectAllow {
			t.Errorf("%s: ordinary stop refused: %+v", level, d)
		}
	}
}
