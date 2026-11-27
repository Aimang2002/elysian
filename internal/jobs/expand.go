package jobs

import (
	"fmt"
	"sort"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/registry"
)

// started reports whether a unit counts as running for its dependents:
// running, starting, or a oneshot that completed.
func started(v registry.View) bool {
	ph := v.Status.Phase
	return ph == core.PhaseRunning || ph == core.PhaseStarting || (ph == core.PhaseExited && v.Status.Completed)
}

// Expand looks beyond the targets of a start or stop request (SPEC-0005
// 3.2). Starting: every unit in the targets' dependency closure that is
// not running is added (withDeps, when its provider can start it) or
// reported as a warning. Stopping: every running unit that depends on a
// target, directly or not, is added (withDependents) or reported. Other
// actions expand nothing. all is the whole unit table; targets are keyed
// by unit name. Dependencies may name units of any provider (by name or
// full id). The result is deterministic.
func Expand(all []registry.View, action core.Action, targets map[string]registry.View, withDeps, withDependents bool) (map[string]registry.View, []core.PlanWarning) {
	byName := make(map[string]registry.View, len(all))
	for _, v := range all {
		byName[v.ID.Name] = v
	}
	added := map[string]registry.View{}
	var warnings []core.PlanWarning
	in := func(n string) bool {
		_, t := targets[n]
		_, a := added[n]
		return t || a
	}
	roots := make([]string, 0, len(targets))
	for n := range targets {
		roots = append(roots, n)
	}
	sort.Strings(roots)
	seen := map[string]bool{}
	switch action {
	case core.ActionStart:
		queue := append([]string(nil), roots...)
		missing := map[string]bool{}
		for len(queue) > 0 {
			n := queue[0]
			queue = queue[1:]
			v, ok := byName[n]
			if t, isTarget := targets[n]; isTarget {
				v, ok = t, true
			}
			if !ok {
				continue
			}
			deps := make([]string, 0, len(v.Unit.Spec.DependsOn))
			for _, d := range v.Unit.Spec.DependsOn {
				deps = append(deps, core.DependencyName(d))
			}
			sort.Strings(deps)
			for _, d := range deps {
				dv, exists := byName[d]
				switch {
				case !exists:
					if !missing[d] {
						missing[d] = true
						warnings = append(warnings, core.PlanWarning{Code: core.WarnDependencyMissing, Unit: d, For: n,
							Message: fmt.Sprintf("%s depends on %s, which does not exist", n, d)})
					}
					continue
				case in(d) || seen[d]:
					continue
				}
				seen[d] = true
				queue = append(queue, d)
				if started(dv) {
					continue
				}
				switch {
				case withDeps && dv.Capabilities.Has(core.CapStart):
					added[d] = dv
				case withDeps:
					warnings = append(warnings, core.PlanWarning{Code: core.WarnDependencyNotStartable, Unit: d, For: n,
						Message: fmt.Sprintf("dependency %s of %s is not running and cannot be started by the panel", d, n)})
				default:
					warnings = append(warnings, core.PlanWarning{Code: core.WarnDependencyNotRunning, Unit: d, For: n,
						Message: fmt.Sprintf("dependency %s of %s is not running", d, n)})
				}
			}
		}
	case core.ActionStop:
		dependents := map[string][]string{}
		for _, v := range all {
			for _, d := range v.Unit.Spec.DependsOn {
				if dn := core.DependencyName(d); dn != v.ID.Name {
					dependents[dn] = append(dependents[dn], v.ID.Name)
				}
			}
		}
		queue := append([]string(nil), roots...)
		for len(queue) > 0 {
			n := queue[0]
			queue = queue[1:]
			ds := append([]string(nil), dependents[n]...)
			sort.Strings(ds)
			for _, d := range ds {
				if in(d) || seen[d] {
					continue
				}
				seen[d] = true
				queue = append(queue, d)
				dv := byName[d]
				if !dv.Status.Phase.Active() {
					continue
				}
				if withDependents && dv.Capabilities.Has(core.CapStop) {
					added[d] = dv
					continue
				}
				warnings = append(warnings, core.PlanWarning{Code: core.WarnDependentRunning, Unit: d, For: n,
					Message: fmt.Sprintf("%s depends on %s and is running", d, n)})
			}
		}
	}
	return added, warnings
}
