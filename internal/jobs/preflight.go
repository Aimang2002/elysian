package jobs

import (
	"context"
	"reflect"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/registry"
)

// preflight computes warnings and effects of a job. Callers only invoke
// it for principals the policy allows to run the job: warnings reveal
// whether files exist on the server.
func (e *Engine) preflight(ctx context.Context, req core.JobRequest, job *core.Job, views map[string]registry.View) *core.Preflight {
	pf := &core.Preflight{Warnings: []core.PreflightIssue{}, Effects: []core.PreflightEffect{}}
	effect := func(code, msg string, params map[string]string) {
		pf.Effects = append(pf.Effects, core.PreflightEffect{Code: code, Message: msg, Params: params})
	}
	switch req.Action {
	case core.ActionApply:
		u := *req.Spec
		p, ok := e.opts.Providers.Get(u.Spec.Provider)
		if !ok {
			return pf
		}
		raw := u.Raw(e.opts.Units.Node())
		if pre, ok := p.(core.Preflighter); ok {
			if w := pre.Preflight(ctx, raw); w != nil {
				pf.Warnings = w
			}
		}
		autoRepair := false
		if d, ok := p.(core.Defaulter); ok {
			autoRepair = d.Defaults().AutoRepair
		}
		if u.Spec.AutoRepair != nil {
			autoRepair = *u.Spec.AutoRepair
		}
		before := job.SpecBefore
		if before == nil {
			if u.Spec.Enabled && autoRepair {
				effect(core.EffectCreateAndStart, "the unit will be created and started now (start on boot is on)", nil)
			} else {
				effect(core.EffectCreateStopped, "the unit will be created and stay stopped", nil)
			}
			return pf
		}
		if reflect.DeepEqual(*before, withDefaults(u)) {
			effect(core.EffectNoChange, "nothing changes", nil)
			return pf
		}
		processChanged := false
		if f, ok := p.(core.ConfigFingerprinter); ok {
			oldFP, _ := f.Fingerprint(before.Raw(e.opts.Units.Node()))
			newFP, _ := f.Fingerprint(raw)
			processChanged = oldFP != newFP
		}
		v := views[u.Metadata.Name]
		running := v.Status.Phase.Active()
		if processChanged && running {
			if req.RestartAfter {
				effect(core.EffectRestartNow, "the unit will be restarted with the new configuration", nil)
			} else {
				effect(core.EffectRestartRequired, "process settings take effect at the next start; the running process keeps the old ones", nil)
			}
		}
		if before.Spec.Enabled != u.Spec.Enabled {
			if u.Spec.Enabled {
				effect(core.EffectEnableBoot, "the unit will start on boot", nil)
			} else {
				effect(core.EffectDisableBoot, "the unit will no longer start on boot", nil)
			}
		}
		if !processChanged || !running {
			effect(core.EffectAppliesNow, "the changes apply immediately", nil)
		} else if genericChanged(*before, u) {
			effect(core.EffectAppliesNow, "the other changes apply immediately", nil)
		}
	case core.ActionDelete:
		effect(core.EffectStopThenDelete, "the unit will be stopped, then its configuration deleted", nil)
	case core.ActionEnable:
		effect(core.EffectEnableBoot, "the unit will start on boot; the process is not touched", nil)
	case core.ActionDisable:
		effect(core.EffectDisableBoot, "the unit will no longer start on boot; the process is not touched", nil)
	case core.ActionStart, core.ActionStop:
		if req.SetEnabled != nil {
			if *req.SetEnabled {
				effect(core.EffectEnableBoot, "the unit will also start on boot", nil)
			} else {
				effect(core.EffectDisableBoot, "the unit will also no longer start on boot", nil)
			}
		}
	}
	return pf
}

func withDefaults(u core.Unit) core.Unit {
	if u.APIVersion == "" {
		u.APIVersion = core.APIVersion
	}
	if u.Kind == "" {
		u.Kind = core.KindUnit
	}
	return u
}

// genericChanged reports changes outside the provider sections.
func genericChanged(a, b core.Unit) bool {
	a.Spec.Config, b.Spec.Config = nil, nil
	a, b = withDefaults(a), withDefaults(b)
	return !reflect.DeepEqual(a, b)
}
