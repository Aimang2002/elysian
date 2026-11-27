// Package policy holds the policy registry and the built-in policy.
package policy

import (
	"context"

	"github.com/Aimang2002/operations/internal/core"
)

// Registry is the Policy registry.
type Registry = core.Registry[core.Policy]

// NewRegistry returns a registry containing the built-in policy with the
// deployment's access path level (ADR-0013).
func NewRegistry(level core.AccessPathLevel) *Registry {
	r := core.NewRegistry[core.Policy]("policy")
	_ = r.Register(BuiltinName, Builtin{AccessPath: AccessPath(level)})
	return r
}

// BuiltinName is the name of the built-in policy.
const BuiltinName = "builtin"

// Builtin is the M3 policy (ADR-0014 sections 1-2, the M3 row of section
// 6). It decides in this order:
//
//  1. the forbidden zone: tokens:manage, policy:manage and
//     automation:resume are for user principals only;
//  2. an explicit deny statement covering the permission and a target;
//  3. coverage: an allow statement must hold the permission and its
//     resource scope must cover every target (default deny), the refusal
//     names the first target not covered;
//  4. the access path level (ADR-0013, SPEC-0005 A4);
//  5. allow.
//
// Users act through their role's statements (admin: everything), system
// principals are allowed everything outside the forbidden zone, tokens and
// agents through their own statements. The risk is computed and recorded
// but no longer decides (approval tiers are M5). PermNone requests are
// allowed for any principal.
type Builtin struct {
	// AccessPath is step 4 (nil: always go on).
	AccessPath AccessPathCheck
}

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
	if p.IsZero() {
		d.Reason = "no principal"
		return d, nil
	}
	perm := req.Permission
	if perm == "" {
		d.Reason = "the request names no permission"
		return d, nil
	}
	if perm == core.PermNone {
		d.Effect, d.Reason = core.EffectAllow, "open to every principal"
		return d, nil
	}
	if !perm.Known() {
		d.Reason = "unknown permission " + string(perm)
		return d, nil
	}
	// 1. Forbidden zone.
	if perm.Forbidden() && p.Kind != core.PrincipalUser {
		d.Reason = string(perm) + " is in the forbidden zone: only a user may do it"
		return d, nil
	}
	if p.Kind == core.PrincipalSystem {
		// The manager's own components hold every permission outside the
		// forbidden zone, but the access path level still applies: the
		// reconciler must not become a way around `locked` (ADR-0013).
		if b.AccessPath != nil {
			if refusal := b.AccessPath(req); refusal != nil {
				d.Reason, d.ReasonCode = refusal.Message, refusal.Code
				return d, nil
			}
		}
		d.Effect, d.Reason = core.EffectAllow, "system principal"
		return d, nil
	}
	ids := make([]core.UnitID, 0, len(req.Targets))
	for _, t := range req.Targets {
		ids = append(ids, t.ID)
	}
	// 2 and 3. Explicit deny, then coverage.
	g := core.CheckStatements(p.EffectiveStatements(), perm, ids)
	if !g.Allowed {
		d.Reason = g.Reason
		return d, nil
	}
	// 4. Access path level (A4).
	if b.AccessPath != nil {
		if refusal := b.AccessPath(req); refusal != nil {
			d.Reason, d.ReasonCode = refusal.Message, refusal.Code
			return d, nil
		}
	}
	// 5. Allow.
	d.Effect = core.EffectAllow
	switch p.Kind {
	case core.PrincipalUser:
		d.Reason = string(p.Role) + " user holds " + string(perm)
	default:
		d.Reason = "a statement grants " + string(perm)
	}
	return d, nil
}
