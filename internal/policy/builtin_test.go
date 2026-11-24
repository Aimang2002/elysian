package policy

import (
	"context"
	"testing"

	"github.com/Aimang2002/operations/internal/core"
)

func TestBuiltin(t *testing.T) {
	admin := core.Principal{Kind: core.PrincipalUser, ID: "u", Role: core.RoleAdmin}
	operator := core.Principal{Kind: core.PrincipalUser, ID: "o", Role: core.RoleOperator}
	viewer := core.Principal{Kind: core.PrincipalUser, ID: "v", Role: core.RoleViewer}
	readTok := core.Principal{Kind: core.PrincipalToken, ID: "t1", Scopes: []core.Scope{core.ScopeRead}}
	opTok := core.Principal{Kind: core.PrincipalToken, ID: "t2", Scopes: []core.Scope{core.ScopeOperate}}
	adminTok := core.Principal{Kind: core.PrincipalToken, ID: "t3", Scopes: []core.Scope{core.ScopeAdmin}}
	agent := core.Principal{Kind: core.PrincipalAgent, ID: "a", Scopes: []core.Scope{core.ScopeOperate}}
	adminAgent := core.Principal{Kind: core.PrincipalAgent, ID: "a2", Scopes: []core.Scope{core.ScopeAdmin}}
	sys := core.SystemPrincipal("reconciler")
	plain := []core.PolicyTarget{{ID: core.UnitID{Node: "local", Provider: "process", Name: "x"}}}
	protected := []core.PolicyTarget{{ID: core.UnitID{Node: "local", Provider: "process", Name: "frp"}, Protected: true}}

	cases := []struct {
		name    string
		p       core.Principal
		risk    core.Risk
		targets []core.PolicyTarget
		want    core.Effect
	}{
		{"admin R3", admin, core.RiskR3, plain, core.EffectAllow},
		{"operator R2", operator, core.RiskR2, plain, core.EffectAllow},
		{"operator R3", operator, core.RiskR3, plain, core.EffectDeny},
		{"viewer R1", viewer, core.RiskR1, plain, core.EffectDeny},
		{"read token R0", readTok, core.RiskR0, plain, core.EffectAllow},
		{"read token R1", readTok, core.RiskR1, plain, core.EffectDeny},
		{"operate token R2", opTok, core.RiskR2, plain, core.EffectAllow},
		{"operate token R3", opTok, core.RiskR3, plain, core.EffectDeny},
		{"admin token R3", adminTok, core.RiskR3, plain, core.EffectAllow},
		{"agent R1", agent, core.RiskR1, plain, core.EffectAllow},
		{"agent protected", agent, core.RiskR1, protected, core.EffectDeny},
		{"admin agent forbidden", adminAgent, core.RiskForbidden, plain, core.EffectDeny},
		{"system", sys, core.RiskR2, plain, core.EffectAllow},
		{"nobody", core.Principal{}, core.RiskR0, plain, core.EffectDeny},
		{"token without scope", core.Principal{Kind: core.PrincipalToken, ID: "t"}, core.RiskR0, plain, core.EffectDeny},
	}
	for _, c := range cases {
		d, err := Builtin{}.Decide(context.Background(), core.PolicyRequest{Principal: c.p, Risk: c.risk, Targets: c.targets})
		if err != nil || d.Effect != c.want || d.Policy != BuiltinName || d.Reason == "" {
			t.Errorf("%s: got %+v %v, want %s", c.name, d, err, c.want)
		}
	}
	if _, ok := NewRegistry().Get(BuiltinName); !ok {
		t.Fatal("builtin not registered")
	}
}
