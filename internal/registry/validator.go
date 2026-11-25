// Package registry holds the unit table (spec, status and capabilities of
// every unit) and the semantic spec validator.
package registry

import (
	"strconv"
	"strings"
	"time"

	"github.com/Aimang2002/operations/internal/core"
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
		ve.Add("spec.provider", "unknown or disabled provider %q (available: %s)", u.Spec.Provider, strings.Join(v.providers.Names(), ", "))
	} else {
		ve.Merge("spec", p.Validate(u.Raw(v.node)))
	}
	if h := u.Spec.Health; h != nil {
		f, ok := v.probes.Get(h.Type)
		switch {
		case h.Type == "":
			ve.Add("spec.health.type", "required (available: %s)", strings.Join(v.probes.Names(), ", "))
		case !ok:
			ve.Add("spec.health.type", "unknown probe type %q (available: %s)", h.Type, strings.Join(v.probes.Names(), ", "))
		default:
			ve.Merge("spec.health", f.Validate(*h))
		}
		if h.Interval != 0 && h.Interval.D() < 100*time.Millisecond {
			ve.Add("spec.health.interval", "must be at least 100ms")
		}
		if h.Timeout != 0 && h.Timeout.D() < 10*time.Millisecond {
			ve.Add("spec.health.timeout", "must be at least 10ms")
		}
		if h.StartPeriod < 0 {
			ve.Add("spec.health.start_period", "must not be negative")
		}
		if h.Failures < 0 {
			ve.Add("spec.health.failures", "must not be negative")
		}
		switch h.EffectiveOnUnhealthy() {
		case core.OnUnhealthyNone, core.OnUnhealthyRestart, core.OnUnhealthyNotify:
		default:
			ve.Add("spec.health.on_unhealthy", "must be none, restart or notify")
		}
	}
	for i, l := range u.Spec.Links {
		if l.URL == "" {
			ve.Add("spec.links."+strconv.Itoa(i)+".url", "required")
		}
	}
	names := map[string]bool{}
	for _, x := range set {
		names[x.Metadata.Name] = true
	}
	for i, d := range u.Spec.DependsOn {
		field := "spec.depends_on." + strconv.Itoa(i)
		name := core.DependencyName(d)
		switch {
		case d.Unit == "":
			ve.Add(field+".unit", "required")
		case name == u.Metadata.Name:
			ve.Add(field+".unit", "a unit cannot depend on itself")
		case !names[name]:
			ve.Add(field+".unit", "unknown unit %q", d.Unit)
		}
		if strings.Contains(d.Unit, "/") {
			if id, err := core.ParseUnitID(d.Unit); err != nil || id.Node != v.node {
				ve.Add(field+".unit", "must be a unit name or an id on node %q", v.node)
			}
		}
		switch d.EffectiveCondition() {
		case core.ConditionStarted, core.ConditionHealthy:
		default:
			ve.Add(field+".condition", "must be started or healthy")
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
