// Package registry holds the unit table (spec, status and capabilities of
// every unit) and the semantic spec validator.
package registry

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// Validator implements core.SpecValidator with the checks that need the
// extension registries: known provider, the provider's own validation,
// probe validation and dependencies.
type Validator struct {
	node      string
	providers *core.Registry[core.Provider]
	probes    *core.Registry[core.ProbeFactory]
}

var _ core.SpecValidator = (*Validator)(nil)

// sameObject reports whether two provider sections name the same object:
// the same keys with the same values (a leading "/" of a container name
// does not count).
func sameObject(a, b any) bool {
	ma, ok1 := a.(map[string]any)
	mb, ok2 := b.(map[string]any)
	if !ok1 || !ok2 || len(ma) == 0 || len(ma) != len(mb) {
		return false
	}
	norm := func(v any) string { return strings.TrimPrefix(fmt.Sprint(v), "/") }
	for k, v := range ma {
		w, ok := mb[k]
		if !ok || norm(v) != norm(w) {
			return false
		}
	}
	return true
}

// NewValidator creates a validator.
func NewValidator(node string, providers *core.Registry[core.Provider], probes *core.Registry[core.ProbeFactory]) *Validator {
	return &Validator{node: node, providers: providers, probes: probes}
}

// ValidateUnit implements core.SpecValidator. Field paths are relative to
// the document root. A dependency cycle is reported as a
// dependency_cycle error.
func (v *Validator) ValidateUnit(u core.Unit, set []core.Unit) error {
	ve := &core.ValidationError{}
	p, ok := v.providers.Get(u.Spec.Provider)
	if !ok {
		ve.AddC("spec.provider", core.FieldUnknownRef, core.P("kind", "provider", "value", u.Spec.Provider, "known", strings.Join(v.providers.Names(), ", ")), "unknown or disabled provider %q (available: %s)", u.Spec.Provider, strings.Join(v.providers.Names(), ", "))
	} else {
		ve.Merge("spec", p.Validate(u.Raw(v.node)))
	}
	if h := u.Spec.Health; h != nil {
		f, ok := v.probes.Get(h.Type)
		switch {
		case h.Type == "":
			ve.AddC("spec.health.type", core.FieldRequired, nil, "required (available: %s)", strings.Join(v.probes.Names(), ", "))
		case !ok:
			ve.AddC("spec.health.type", core.FieldUnknownRef, core.P("kind", "probe", "value", h.Type, "known", strings.Join(v.probes.Names(), ", ")), "unknown probe type %q (available: %s)", h.Type, strings.Join(v.probes.Names(), ", "))
		default:
			ve.Merge("spec.health", f.Validate(*h))
		}
		if h.Interval != 0 && h.Interval.D() < 100*time.Millisecond {
			ve.AddC("spec.health.interval", core.FieldMin, core.P("min", "100ms"), "must be at least 100ms")
		}
		if h.Timeout != 0 && h.Timeout.D() < 10*time.Millisecond {
			ve.AddC("spec.health.timeout", core.FieldMin, core.P("min", "10ms"), "must be at least 10ms")
		}
		if h.StartPeriod < 0 {
			ve.AddC("spec.health.start_period", core.FieldMin, core.P("min", "0"), "must not be negative")
		}
		if h.Failures < 0 {
			ve.AddC("spec.health.failures", core.FieldMin, core.P("min", "0"), "must not be negative")
		}
		switch h.EffectiveOnUnhealthy() {
		case core.OnUnhealthyNone, core.OnUnhealthyRestart, core.OnUnhealthyNotify:
		default:
			ve.AddC("spec.health.on_unhealthy", core.FieldOneOf, core.P("values", "none, restart, notify"), "must be none, restart or notify")
		}
	}
	for i, l := range u.Spec.Links {
		field := "spec.links." + strconv.Itoa(i) + ".url"
		if l.URL == "" {
			ve.AddC(field, core.FieldRequired, nil, "required")
		} else if lu, err := url.Parse(l.URL); err != nil || (lu.Scheme != "http" && lu.Scheme != "https") || lu.Host == "" {
			// A link is opened by whoever reads the unit: only web
			// addresses (SPEC-0013 B2), no javascript:, file: or data:.
			ve.AddC(field, core.FieldInvalid, core.P("value", l.URL), "must be an http:// or https:// address")
		}
	}
	// SPEC-0013 B3: the object an access path unit manages (a systemd
	// unit, a container) is managed by that unit only. A second unit on
	// the same object would be an ordinary one that anyone with the
	// permission could stop, taking the channel away.
	if _, discovers := p.(core.Discoverer); ok && discovers && !u.Spec.AccessPath {
		for _, x := range set {
			if x.Metadata.Name != u.Metadata.Name && x.Spec.AccessPath && x.Spec.Provider == u.Spec.Provider &&
				sameObject(u.Spec.Config[u.Spec.Provider], x.Spec.Config[x.Spec.Provider]) {
				ve.AddC("spec."+u.Spec.Provider, core.FieldDuplicate, core.P("value", x.Metadata.Name),
					"already managed by the access path unit %q; only that unit may manage it", x.Metadata.Name)
			}
		}
	}
	names := map[string]bool{}
	providerOf := map[string]string{}
	for _, x := range set {
		names[x.Metadata.Name] = true
		providerOf[x.Metadata.Name] = x.Spec.Provider
	}
	for i, d := range u.Spec.DependsOn {
		field := "spec.depends_on." + strconv.Itoa(i)
		name := core.DependencyName(d)
		switch {
		case d.Unit == "":
			ve.AddC(field+".unit", core.FieldRequired, nil, "required")
		case name == u.Metadata.Name:
			ve.AddC(field+".unit", core.FieldSelfDependency, nil, "a unit cannot depend on itself")
		case !names[name]:
			ve.AddC(field+".unit", core.FieldUnknownRef, core.P("kind", "unit", "value", d.Unit), "unknown unit %q", d.Unit)
		}
		if strings.Contains(d.Unit, "/") {
			id, err := core.ParseUnitID(d.Unit)
			switch {
			case err != nil || id.Node != v.node:
				ve.AddC(field+".unit", core.FieldInvalid, core.P("value", d.Unit), "must be a unit name or an id on node %q", v.node)
			case names[name] && providerOf[name] != id.Provider:
				// A full id names the provider too: it must be the unit's
				// (any provider may be a dependency of any other).
				ve.AddC(field+".unit", core.FieldUnknownRef, core.P("kind", "unit", "value", d.Unit), "unknown unit %q (%s is a %s unit)", d.Unit, name, providerOf[name])
			}
		}
		switch d.EffectiveCondition() {
		case core.ConditionStarted, core.ConditionHealthy:
		default:
			ve.AddC(field+".condition", core.FieldOneOf, core.P("values", "started, healthy"), "must be started or healthy")
		}
	}
	if err := ve.Err(); err != nil {
		return err
	}
	if cycle := core.FindCycle(core.DependencyMap(set)); cycle != nil {
		for _, n := range cycle {
			if n == u.Metadata.Name {
				return core.Errorf(core.CodeDependencyCycle, "dependency cycle: %s", strings.Join(cycle, " -> ")).
					WithHint("remove one of the depends_on entries in the cycle").WithDetail("cycle", cycle)
			}
		}
	}
	return nil
}
