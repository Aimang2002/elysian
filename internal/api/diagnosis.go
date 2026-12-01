package api

import (
	"context"
	"net/http"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/registry"
)

// GET /units/{id}/diagnosis (SPEC-0007 3.4): what an agent needs to
// troubleshoot a unit in one answer. Logs need logs:read on the unit and
// are left out, with the reason, otherwise. Every text in the answer goes
// through the redactor.

type diagDependency struct {
	Unit   string     `json:"unit"`
	Exists bool       `json:"exists"`
	Phase  core.Phase `json:"phase,omitempty"`
	Sync   core.Sync  `json:"sync,omitempty"`
	Health string     `json:"health,omitempty"`
}

// diagAction is what the caller may do with the unit, judged as a dry run
// (architect, 2026-12-01): a require_plan statement then shows its effect,
// and NeedsPlan says that the execution must carry a dry run's plan_id.
type diagAction struct {
	Action     core.Action     `json:"action"`
	Permission core.Permission `json:"permission"`
	Effect     core.Effect     `json:"effect"`
	NeedsPlan  bool            `json:"needs_plan,omitempty"`
	ReasonCode string          `json:"reason_code,omitempty"`
	Reason     string          `json:"reason,omitempty"`
}

type diagnosis struct {
	Unit          string           `json:"unit"`
	Title         string           `json:"title,omitempty"`
	Provider      string           `json:"provider"`
	Status        core.Status      `json:"status"`
	Intent        core.Intent      `json:"intent"`
	Enabled       bool             `json:"enabled"`
	LastChange    *core.Event      `json:"last_change,omitempty"`
	HealthHistory []core.Event     `json:"health_history"`
	Events        []core.Event     `json:"events"`
	Logs          []core.LogLine   `json:"logs,omitempty"`
	LogsOmitted   string           `json:"logs_omitted,omitempty"`
	Dependencies  []diagDependency `json:"dependencies"`
	Dependents    []diagDependency `json:"dependents"`
	Alerts        []core.Alert     `json:"alerts"`
	Resources     *core.Stats      `json:"resources,omitempty"`
	Actions       []diagAction     `json:"actions"`
	GeneratedAt   time.Time        `json:"generated_at"`
}

func depOf(id string, v registry.View, ok bool) diagDependency {
	d := diagDependency{Unit: id, Exists: ok}
	if ok {
		d.Phase, d.Sync, d.Health = v.Status.Phase, v.Status.Sync, string(v.Status.Health)
	}
	return d
}

func (s *Server) unitDiagnosis(w http.ResponseWriter, r *http.Request) error {
	v, err := s.lookupUnit(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	info := infoFrom(ctx)
	red := s.d.Redactor
	out := diagnosis{Unit: v.ID.String(), Title: red.String(v.Unit.Metadata.Title), Provider: v.Unit.Spec.Provider, Status: v.Status,
		Intent: v.Status.Intent, Enabled: v.Unit.Spec.Enabled, GeneratedAt: s.d.Clock.Now(),
		HealthHistory: []core.Event{}, Events: []core.Event{}, Dependencies: []diagDependency{}, Dependents: []diagDependency{},
		Alerts: []core.Alert{}, Actions: []diagAction{}}
	out.Status.Message, out.Status.HealthMessage = red.String(out.Status.Message), red.String(out.Status.HealthMessage)
	clean := func(evs []core.Event) []core.Event {
		for i := range evs {
			evs[i] = s.redactEvent(evs[i])
		}
		return evs
	}
	if evs, err := s.d.State.ListEvents(ctx, core.EventQuery{Unit: v.ID, Desc: true, Limit: 20}); err == nil {
		out.Events = clean(evs)
	}
	if evs, err := s.d.State.ListEvents(ctx, core.EventQuery{Unit: v.ID, Types: []core.EventType{core.EventUnitPhaseChanged}, Desc: true, Limit: 1}); err == nil && len(evs) > 0 {
		out.LastChange = &clean(evs)[0]
	}
	if evs, err := s.d.State.ListEvents(ctx, core.EventQuery{Unit: v.ID, Types: []core.EventType{core.EventUnitHealthChanged}, Desc: true, Limit: 5}); err == nil {
		out.HealthHistory = clean(evs)
	}
	// Logs: only with logs:read on this unit.
	d, derr := s.d.Policy.Decide(ctx, core.PolicyRequest{Principal: info.principal, Action: "units.logs", Permission: core.PermLogsRead,
		Targets: []core.PolicyTarget{{ID: v.ID}}, Source: info.clientIP})
	switch {
	case derr != nil || d.Effect != core.EffectAllow:
		out.LogsOmitted = "no logs:read on this unit"
	default:
		lines, why := s.logTail(ctx, v, 100)
		out.Logs, out.LogsOmitted = lines, why
	}
	// Dependencies and dependents.
	for _, dep := range v.Unit.Spec.DependsOn {
		name := core.DependencyName(dep)
		dv, ok := s.d.Units.GetByName(name)
		id := name
		if ok {
			id = dv.ID.String()
		}
		out.Dependencies = append(out.Dependencies, depOf(id, dv, ok))
	}
	for _, o := range s.d.Units.List() {
		for _, dep := range o.Unit.Spec.DependsOn {
			if core.DependencyName(dep) == v.ID.Name && o.ID != v.ID {
				out.Dependents = append(out.Dependents, depOf(o.ID.String(), o, true))
			}
		}
	}
	if s.d.Alerts != nil {
		for _, a := range s.d.Alerts.Active() {
			if a.Unit == v.ID {
				a.Summary = red.String(a.Summary)
				out.Alerts = append(out.Alerts, a)
			}
		}
	}
	if s.d.Stats != nil {
		if smp := s.d.Stats.Samples(v.ID); len(smp) > 0 {
			last := smp[len(smp)-1]
			out.Resources = &last
		}
	}
	// What this principal may do with the unit (the /policy/explain
	// summary).
	target := []core.PolicyTarget{{ID: v.ID, Protected: v.Unit.Spec.Protected || v.Unit.Spec.AccessPath, AccessPath: v.Unit.Spec.AccessPath}}
	for _, a := range []core.Action{core.ActionStart, core.ActionRestart, core.ActionStop, core.ActionApply, core.ActionDelete} {
		perm := core.ActionPermission(a)
		req := core.PolicyRequest{Principal: info.principal, Action: a, Permission: perm, Risk: core.ActionRisk(a, 1),
			Targets: target, Source: info.clientIP, ClosesAccessPath: core.ClosesAccessPath(a, nil), DryRun: true}
		d, err := s.d.Policy.Decide(ctx, req)
		if err != nil {
			continue
		}
		act := diagAction{Action: a, Permission: perm, Effect: d.Effect, ReasonCode: d.ReasonCode, Reason: d.Reason}
		if d.Effect != core.EffectDeny {
			req.DryRun = false
			if real, err := s.d.Policy.Decide(ctx, req); err == nil && real.ReasonCode == core.ReasonPlanRequired {
				act.NeedsPlan = true
			}
		}
		out.Actions = append(out.Actions, act)
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// logTail reads the last n log lines of a unit, redacted; why says why
// there are none.
func (s *Server) logTail(ctx context.Context, v registry.View, n int) ([]core.LogLine, string) {
	p, ok := s.d.Providers.Get(v.Unit.Spec.Provider)
	lg, isLogger := p.(core.Logger)
	if !ok || !isLogger {
		return nil, "the unit's provider has no logs"
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st, err := lg.Logs(ctx, v.Ref(), core.LogQuery{Tail: n})
	if err != nil {
		return nil, "logs unavailable: " + s.d.Redactor.String(err.Error())
	}
	defer st.Close()
	lines := []core.LogLine{}
	for {
		l, err := st.Next(ctx)
		if err != nil {
			break
		}
		l.Text = s.d.Redactor.String(l.Text)
		lines = append(lines, l)
	}
	return lines, ""
}
