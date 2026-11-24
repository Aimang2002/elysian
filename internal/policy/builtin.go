// Package policy holds the policy registry and the built-in M0 policy.
package policy

import (
	"context"
	"fmt"

	"github.com/Aimang2002/operations/internal/core"
)

// Registry is the Policy registry.
type Registry = core.Registry[core.Policy]

// NewRegistry returns a registry containing the built-in policy.
func NewRegistry() *Registry {
	r := core.NewRegistry[core.Policy]("policy")
	_ = r.Register(BuiltinName, Builtin{})
	return r
}

// BuiltinName is the name of the built-in policy.
const BuiltinName = "builtin"

// Builtin is the M0 policy (ADR-0008, ai-access.md section 11):
//
//   - system principals (the manager's own components) are allowed;
//   - admin users are allowed everything; operators up to R2; viewers R0;
//   - tokens and agents are limited by their scopes: read = R0,
//     operate = up to R2, admin = everything;
//   - agents can never perform forbidden actions, and any action on a
//     protected unit counts as R3 for them.
//
// Approval tiers, budgets and scope limits by group arrive in M5 as a
// different Policy implementation; callers do not change.
type Builtin struct{}

var _ core.Policy = Builtin{}

// Name implements core.Policy.
func (Builtin) Name() string { return BuiltinName }

// Decide implements core.Policy.
func (b Builtin) Decide(_ context.Context, req core.PolicyRequest) (core.Decision, error) {
	risk := req.Risk
	p := req.Principal
	if p.Kind == core.PrincipalAgent {
		for _, t := range req.Targets {
			if t.Protected && risk < core.RiskR3 {
				risk = core.RiskR3
			}
		}
	}
	d := core.Decision{Policy: BuiltinName, Risk: risk, Effect: core.EffectDeny}
	allowUpTo := func(max core.Risk, why string) {
		if risk <= max {
			d.Effect, d.Reason = core.EffectAllow, why
		} else {
			d.Reason = fmt.Sprintf("%s allows up to %s, action is %s", why, max, risk)
		}
	}
	switch p.Kind {
	case core.PrincipalSystem:
		if risk == core.RiskForbidden {
			d.Reason = "forbidden action"
			return d, nil
		}
		d.Effect, d.Reason = core.EffectAllow, "system principal"
	case core.PrincipalUser:
		switch p.Role {
		case core.RoleAdmin:
			d.Effect, d.Reason = core.EffectAllow, "admin user"
		case core.RoleOperator:
			allowUpTo(core.RiskR2, "operator role")
		case core.RoleViewer:
			allowUpTo(core.RiskR0, "viewer role")
		default:
			d.Reason = "user without a role"
		}
	case core.PrincipalToken, core.PrincipalAgent:
		if p.Kind == core.PrincipalAgent && risk == core.RiskForbidden {
			d.Reason = "agents may never perform this action"
			return d, nil
		}
		switch {
		case p.HasScope(core.ScopeAdmin):
			allowUpTo(core.RiskForbidden, "admin scope")
		case p.HasScope(core.ScopeOperate):
			allowUpTo(core.RiskR2, "operate scope")
		case p.HasScope(core.ScopeRead):
			allowUpTo(core.RiskR0, "read scope")
		default:
			d.Reason = "token without scopes"
		}
	default:
		d.Reason = "unknown principal"
	}
	return d, nil
}
