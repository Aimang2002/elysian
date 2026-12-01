package policy

import (
	"context"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// TestDelegationIntersection: a delegated agent can do only what both it
// and the delegating user hold, and stays an agent for the forbidden zone
// even when the user is an admin (SPEC-0007 3.3).
func TestDelegationIntersection(t *testing.T) {
	b, _ := newPolicy(t, time.Date(2026, 11, 30, 12, 0, 0, 0, cst))
	agentStmts := []core.Statement{{Permissions: []core.Permission{core.PermUnitsRead, core.PermUnitsControl, core.PermUnitsEdit}, Resources: all, Effect: core.EffectAllow}}
	operator := core.Principal{Kind: core.PrincipalUser, ID: "op", Role: core.RoleOperator}
	admin := core.Principal{Kind: core.PrincipalUser, ID: "ad", Role: core.RoleAdmin}
	delegated := func(u core.Principal, extra ...core.Bound) core.Principal {
		return core.Principal{Kind: core.PrincipalAgent, ID: "a", Statements: agentStmts, Chain: []string{u.String(), "agent:a", "session:s"},
			Bounds: append([]core.Bound{{Label: u.String(), Statements: u.EffectiveStatements()}}, extra...)}
	}
	cases := []struct {
		name string
		p    core.Principal
		perm core.Permission
		want core.Effect
		code string
	}{
		{"both hold control", delegated(operator), core.PermUnitsControl, core.EffectAllow, ""},
		{"only the user holds stop", delegated(operator), core.PermUnitsStop, core.EffectDeny, ""},
		{"only the agent holds edit", delegated(operator), core.PermUnitsEdit, core.EffectDeny, ""},
		{"admin delegation: edit", delegated(admin), core.PermUnitsEdit, core.EffectAllow, ""},
		{"narrowed session refuses control", delegated(admin, core.Bound{Label: "session", Statements: []core.Statement{
			{Permissions: []core.Permission{core.PermUnitsRead}, Resources: all, Effect: core.EffectAllow}}}), core.PermUnitsControl, core.EffectDeny, ""},
		{"narrowed to docker", delegated(admin, core.Bound{Label: "session", Statements: []core.Statement{
			{Permissions: []core.Permission{core.PermUnitsControl}, Resources: dockerR, Effect: core.EffectAllow}}}), core.PermUnitsControl, core.EffectDeny, ""},
	}
	for _, c := range cases {
		d, _ := b.Decide(context.Background(), ask(c.p, c.perm, proc))
		if d.Effect != c.want || d.ReasonCode != c.code {
			t.Errorf("%s: %s %q (%s)", c.name, d.Effect, d.ReasonCode, d.Reason)
		}
	}
	// Forbidden zone: an admin's delegation never makes the agent a user.
	full := delegated(admin)
	full.Statements = core.TemplateStatements(core.TemplateAdmin)
	for _, perm := range core.ForbiddenZone {
		d, _ := b.Decide(context.Background(), ask(full, perm))
		if d.Effect != core.EffectDeny || d.ReasonCode != core.ReasonForbiddenZone {
			t.Errorf("delegated agent %s: %+v", perm, d)
		}
	}
}

// TestAgentTemplates: the templates are valid grants, AI 运维 holds no
// operation that is not a job in a require_approval statement, and AI 观察员
// only reads.
func TestAgentTemplates(t *testing.T) {
	for _, name := range core.AgentTemplateNames {
		for i, st := range core.AgentTemplateStatements(name) {
			if err := st.Validate(); err != nil {
				t.Errorf("%s statement %d: %v", name, i, err)
			}
			if st.Effect == core.EffectRequireApproval {
				for _, p := range st.Permissions {
					if p == core.PermGroupsWrite || p == core.PermAlertsRules {
						t.Errorf("%s: %s cannot wait for approval", name, p)
					}
				}
			}
		}
	}
	for _, st := range core.AgentTemplateStatements(core.TemplateAIObserver) {
		for _, p := range st.Permissions {
			if p.Change() {
				t.Errorf("observer holds %s", p)
			}
		}
	}
}

// TestAlertGrant: a runbook's just-in-time principal (system:alert/<rule>
// with one statement) restarts only its unit, nothing else, obeys the
// cooldown and the automation switch; the forbidden zone stays closed.
func TestAlertGrant(t *testing.T) {
	b, clk := newPolicy(t, time.Date(2026, 11, 30, 12, 0, 0, 0, cst))
	jit := core.SystemPrincipal("alert/unit_down")
	jit.Statements = []core.Statement{{Permissions: []core.Permission{core.PermUnitsControl}, Resources: core.Resources{Units: []string{proc.String()}},
		Effect: core.EffectAllow, Conditions: &core.Conditions{CooldownPerUnit: core.Duration(10 * time.Minute)}}}
	if d := charge(t, b, ask(jit, core.PermUnitsControl, proc)); d.Effect != core.EffectAllow {
		t.Fatalf("restart its unit: %+v", d)
	}
	for _, c := range []struct {
		perm core.Permission
		tg   []core.UnitID
		code string
	}{
		{core.PermUnitsControl, []core.UnitID{docker}, ""},
		{core.PermUnitsStop, []core.UnitID{proc}, ""},
		{core.PermUnitsControl, []core.UnitID{proc}, core.ReasonCooldown},
		{core.PermTokensManage, nil, core.ReasonForbiddenZone},
	} {
		if d, _ := b.Decide(context.Background(), ask(jit, c.perm, c.tg...)); d.Effect != core.EffectDeny || d.ReasonCode != c.code {
			t.Errorf("%s %v: %+v", c.perm, c.tg, d)
		}
	}
	clk.add(10 * time.Minute)
	if _, _, err := b.Automation.Set(context.Background(), true, core.Principal{Kind: core.PrincipalUser, ID: "u"}, ""); err != nil {
		t.Fatal(err)
	}
	if d, _ := b.Decide(context.Background(), ask(jit, core.PermUnitsControl, proc)); d.ReasonCode != core.ReasonAutomationPaused {
		t.Fatalf("paused: %+v", d)
	}
}
