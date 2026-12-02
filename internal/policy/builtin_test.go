package policy

import (
	"context"
	"strings"
	"testing"

	"github.com/Aimang2002/operations/internal/core"
)

func id(provider, name string) core.UnitID {
	return core.UnitID{Node: "local", Provider: provider, Name: name}
}

func targets(ids ...core.UnitID) []core.PolicyTarget {
	var out []core.PolicyTarget
	for _, i := range ids {
		out = append(out, core.PolicyTarget{ID: i})
	}
	return out
}

func tokenWith(stmts ...core.Statement) core.Principal {
	return core.Principal{Kind: core.PrincipalToken, ID: "t", Statements: stmts}
}

func allow(perms []core.Permission, r core.Resources) core.Statement {
	return core.Statement{Permissions: perms, Resources: r, Effect: core.EffectAllow}
}

func deny(perms []core.Permission, r core.Resources) core.Statement {
	return core.Statement{Permissions: perms, Resources: r, Effect: core.EffectDeny}
}

var (
	docker  = id("docker", "napcat")
	proc    = id("process", "bot")
	sysd    = id("systemd", "bticket")
	all     = core.Resources{All: true}
	dockerR = core.Resources{Providers: []string{"docker"}}
)

// TestDecisionChain covers each step of the M3 decision order for every
// kind of principal (ADR-0014 section 2): forbidden zone, explicit deny,
// coverage and resource scope, the access path hook, allow.
func TestDecisionChain(t *testing.T) {
	control := []core.Permission{core.PermUnitsRead, core.PermUnitsControl}
	dockerOps := tokenWith(allow(control, dockerR))
	admin := core.Principal{Kind: core.PrincipalUser, ID: "u", Role: core.RoleAdmin}
	operator := core.Principal{Kind: core.PrincipalUser, ID: "o", Role: core.RoleOperator}
	viewer := core.Principal{Kind: core.PrincipalUser, ID: "v", Role: core.RoleViewer}
	local := admin
	local.Channel = core.ChannelLocal
	sys := core.SystemPrincipal("reconciler")
	agent := core.Principal{Kind: core.PrincipalAgent, ID: "a", Statements: core.TemplateStatements(core.TemplateAdmin)}
	adminTok := tokenWith(core.TemplateStatements(core.TemplateAdmin)...)
	cases := []struct {
		name    string
		p       core.Principal
		perm    core.Permission
		targets []core.PolicyTarget
		want    core.Effect
		reason  string // a substring of the refusal
	}{
		// 1. Forbidden zone.
		{"admin user manages tokens", admin, core.PermTokensManage, nil, core.EffectAllow, ""},
		{"local channel manages tokens", local, core.PermTokensManage, nil, core.EffectAllow, ""},
		{"admin token cannot manage tokens", adminTok, core.PermTokensManage, nil, core.EffectDeny, "forbidden zone"},
		{"agent cannot resume automation", agent, core.PermAutomationResume, nil, core.EffectDeny, "forbidden zone"},
		{"system cannot manage policy", sys, core.PermPolicyManage, nil, core.EffectDeny, "forbidden zone"},
		{"operator user has no tokens:manage", operator, core.PermTokensManage, nil, core.EffectDeny, "no statement"},
		// 2. Explicit deny wins.
		{"deny beats allow", tokenWith(allow(control, all), deny([]core.Permission{core.PermUnitsControl}, dockerR)),
			core.PermUnitsControl, targets(docker), core.EffectDeny, "explicitly denied"},
		{"deny elsewhere does not matter", tokenWith(allow(control, all), deny([]core.Permission{core.PermUnitsControl}, dockerR)),
			core.PermUnitsControl, targets(proc), core.EffectAllow, ""},
		{"deny of all without targets", tokenWith(allow(control, all), deny([]core.Permission{core.PermUnitsControl}, all)),
			core.PermUnitsControl, nil, core.EffectDeny, "explicitly denied"},
		// 3. Coverage and resource scope.
		{"docker token restarts docker", dockerOps, core.PermUnitsControl, targets(docker), core.EffectAllow, ""},
		{"docker token on a process unit", dockerOps, core.PermUnitsControl, targets(proc), core.EffectDeny, "does not cover local/process/bot"},
		{"docker token cannot stop", dockerOps, core.PermUnitsStop, targets(docker), core.EffectDeny, "no statement grants units:stop"},
		{"batch: one target outside the scope", dockerOps, core.PermUnitsControl, targets(docker, sysd), core.EffectDeny, "local/systemd/bticket"},
		{"route check without targets", dockerOps, core.PermUnitsRead, nil, core.EffectAllow, ""},
		{"unit list scope", tokenWith(allow(control, core.Resources{Units: []string{"local/process/bot"}})), core.PermUnitsControl, targets(proc), core.EffectAllow, ""},
		{"empty token", tokenWith(), core.PermUnitsRead, nil, core.EffectDeny, "no statement"},
		{"viewer cannot start", viewer, core.PermUnitsControl, targets(proc), core.EffectDeny, ""},
		{"operator can stop", operator, core.PermUnitsStop, targets(proc), core.EffectAllow, ""},
		{"operator cannot edit", operator, core.PermUnitsEdit, targets(proc), core.EffectDeny, ""},
		{"system repairs", sys, core.PermUnitsControl, targets(proc), core.EffectAllow, ""},
		// Other.
		{"none is open", tokenWith(), core.PermNone, nil, core.EffectAllow, ""},
		{"unknown permission", admin, "units:fly", nil, core.EffectDeny, "unknown permission"},
		{"no permission named", admin, "", nil, core.EffectDeny, "names no permission"},
		{"nobody", core.Principal{}, core.PermUnitsRead, nil, core.EffectDeny, "no principal"},
	}
	for _, c := range cases {
		d, err := Builtin{}.Decide(context.Background(), core.PolicyRequest{Principal: c.p, Permission: c.perm, Risk: core.RiskR1, Targets: c.targets})
		if err != nil || d.Effect != c.want || d.Policy != BuiltinName || d.Reason == "" {
			t.Errorf("%s: got %+v %v, want %s", c.name, d, err, c.want)
			continue
		}
		if c.reason != "" && !strings.Contains(d.Reason, c.reason) {
			t.Errorf("%s: reason %q lacks %q", c.name, d.Reason, c.reason)
		}
	}
	// 4. The access path hook runs after coverage and can refuse.
	hook := Builtin{AccessPath: func(r core.PolicyRequest) *core.Refusal {
		if r.Permission == core.PermUnitsStop {
			return &core.Refusal{Code: core.ReasonAccessPathLocked, Message: "access_path_locked"}
		}
		return nil
	}}
	if d, _ := hook.Decide(context.Background(), core.PolicyRequest{Principal: admin, Permission: core.PermUnitsStop, Targets: targets(proc)}); d.Effect != core.EffectDeny || d.ReasonCode != core.ReasonAccessPathLocked {
		t.Fatalf("hook: %+v", d)
	}
	if d, _ := hook.Decide(context.Background(), core.PolicyRequest{Principal: dockerOps, Permission: core.PermUnitsStop, Targets: targets(docker)}); d.ReasonCode == core.ReasonAccessPathLocked {
		t.Fatal("the hook ran before coverage")
	}
	// Risk is still computed (agents on protected units count R3).
	d, _ := Builtin{}.Decide(context.Background(), core.PolicyRequest{Principal: agent, Permission: core.PermUnitsControl, Risk: core.RiskR1,
		Targets: []core.PolicyTarget{{ID: proc, Protected: true}}})
	if d.Risk != core.RiskR3 {
		t.Fatalf("risk %s", d.Risk)
	}
	if _, ok := NewRegistry(Builtin{AccessPath: AccessPath(core.AccessPathConfirm)}).Get(BuiltinName); !ok {
		t.Fatal("builtin not registered")
	}
}

// oldDecide is the pre-M3 built-in policy for tokens: read = R0,
// operate = up to R2, admin = everything (including the forbidden risk).
func oldDecide(scope core.Scope, risk core.Risk) core.Effect {
	max := map[core.Scope]core.Risk{core.ScopeRead: core.RiskR0, core.ScopeOperate: core.RiskR2, core.ScopeAdmin: core.RiskForbidden}[scope]
	if risk <= max {
		return core.EffectAllow
	}
	return core.EffectDeny
}

// TestMigrationKeepsDecisions: every operation of the API (its permission
// and route risk) is decided the same for an old token and its migrated
// template, except that admin tokens lose the forbidden zone (the one
// intended change, ADR-0014).
func TestMigrationKeepsDecisions(t *testing.T) {
	ops := []struct {
		perm core.Permission
		risk core.Risk
	}{
		{core.PermUnitsRead, core.RiskR0}, {core.PermLogsRead, core.RiskR0}, {core.PermJobsRead, core.RiskR0},
		{core.PermBootsRead, core.RiskR0}, {core.PermAuditRead, core.RiskR0},
		{core.PermUnitsControl, core.RiskR1}, {core.PermUnitsStop, core.RiskR2}, {core.PermGroupsWrite, core.RiskR2},
		{core.PermUnitsEdit, core.RiskR3}, {core.PermUnitsDelete, core.RiskR3}, {core.PermInboxManage, core.RiskR3},
		{core.PermTokensManage, core.RiskForbidden},
	}
	for _, sc := range []core.Scope{core.ScopeRead, core.ScopeOperate, core.ScopeAdmin} {
		p := core.Principal{Kind: core.PrincipalToken, ID: "t", Scopes: []core.Scope{sc}, Statements: core.TemplateStatements(core.ScopeTemplate([]core.Scope{sc}))}
		for _, op := range ops {
			for _, tg := range [][]core.PolicyTarget{nil, targets(proc), targets(docker, sysd)} {
				d, _ := Builtin{}.Decide(context.Background(), core.PolicyRequest{Principal: p, Permission: op.perm, Risk: op.risk, Targets: tg})
				want := oldDecide(sc, op.risk)
				if sc == core.ScopeAdmin && op.perm.Forbidden() {
					want = core.EffectDeny // the intended difference
				}
				if d.Effect != want {
					t.Errorf("%s token, %s (%s, %d targets): %s, before the migration %s", sc, op.perm, op.risk, len(tg), d.Effect, want)
				}
			}
		}
	}
}
