package api

import (
	"net/http"
	"slices"
	"time"

	"github.com/Aimang2002/elysian/internal/alert"
	"github.com/Aimang2002/elysian/internal/core"
)

// Alerting endpoints (SPEC-0006 3.6). Read endpoints filter by the
// principal's resource scope of alerts:read (ADR-0014): alerts about a unit
// need the unit, alerts about a provider need the provider, the others
// (disk, boot, manager) need an unrestricted alerts:read.

func (s *Server) alerts() (*alert.Manager, error) {
	if s.d.Alerts == nil {
		return nil, core.NewError(core.CodeUnsupported, "alerting is not available")
	}
	return s.d.Alerts, nil
}

// alertVisible returns whether the request's principal may see an alert.
func (s *Server) alertVisible(r *http.Request) func(core.Alert) bool {
	p := infoFrom(r.Context()).principal
	if p.Kind == core.PrincipalUser || p.Kind == core.PrincipalSystem {
		return func(core.Alert) bool { return true }
	}
	stmts := p.EffectiveStatements()
	allowAll := func(match func(core.Resources) bool) bool {
		for _, st := range stmts {
			if st.Effect == core.EffectDeny && slices.Contains(st.Permissions, core.PermAlertsRead) && match(st.Resources) {
				return false
			}
		}
		for _, st := range stmts {
			if st.Effect == core.EffectAllow && slices.Contains(st.Permissions, core.PermAlertsRead) && match(st.Resources) {
				return true
			}
		}
		return false
	}
	return func(a core.Alert) bool {
		switch {
		case !a.Unit.IsZero():
			return core.CheckStatements(stmts, core.PermAlertsRead, []core.UnitID{a.Unit}).Allowed
		case a.RuleID == alert.RuleProviderUnavailable:
			return allowAll(func(res core.Resources) bool { return res.CoversProvider(a.Target) })
		default:
			return allowAll(func(res core.Resources) bool { return res.All })
		}
	}
}

func alertQuery(r *http.Request) core.AlertQuery {
	q := r.URL.Query()
	var out core.AlertQuery
	for _, v := range splitList(q.Get("state")) {
		out.States = append(out.States, core.AlertState(v))
	}
	for _, v := range splitList(q.Get("severity")) {
		out.Severities = append(out.Severities, core.Severity(v))
	}
	out.Units = splitList(q.Get("unit"))
	out.Rules = splitList(q.Get("rule"))
	return out
}

// AlertCounts are the visible active alerts by state; Unacknowledged is
// the navigation badge (firing and not acknowledged).
type AlertCounts struct {
	Pending        int `json:"pending"`
	Firing         int `json:"firing"`
	Acknowledged   int `json:"acknowledged"`
	Unacknowledged int `json:"unacknowledged"`
}

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request) error {
	m, err := s.alerts()
	if err != nil {
		return err
	}
	p, err := pageParams(r)
	if err != nil {
		return err
	}
	q := alertQuery(r)
	for _, st := range q.States {
		switch st {
		case core.AlertPending, core.AlertFiring, core.AlertAcknowledged, core.AlertResolved, "active":
		default:
			return core.Errorf(core.CodeInvalidArgument, "unknown state %q (pending, firing, acknowledged, resolved, active)", st)
		}
	}
	for _, sev := range q.Severities {
		if !sev.Valid() {
			return core.Errorf(core.CodeInvalidArgument, "unknown severity %q", sev)
		}
	}
	all, err := m.List(r.Context(), q)
	if err != nil {
		return err
	}
	visible := s.alertVisible(r)
	items := make([]core.Alert, 0, len(all))
	for _, a := range all {
		if visible(a) {
			items = append(items, a)
		}
	}
	var counts AlertCounts
	for _, a := range m.Active() {
		if !visible(a) {
			continue
		}
		switch a.State {
		case core.AlertPending:
			counts.Pending++
		case core.AlertFiring:
			counts.Firing++
			counts.Unacknowledged++
		case core.AlertAcknowledged:
			counts.Acknowledged++
		}
	}
	pageItems, next, err := offsetPage(r, p, items)
	if err != nil {
		return err
	}
	resp := map[string]any{"counts": counts, "items": pageItems, "total": len(items)}
	if next != "" {
		resp["next_cursor"] = next
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

func (s *Server) getAlert(w http.ResponseWriter, r *http.Request) error {
	m, err := s.alerts()
	if err != nil {
		return err
	}
	a, tl, err := m.Get(r.Context(), r.PathValue("alert_id"))
	if err != nil {
		return err
	}
	if !s.alertVisible(r)(a) {
		return core.Errorf(core.CodeNotFound, "alert %q not found", r.PathValue("alert_id"))
	}
	p, err := pageParams(r)
	if err != nil {
		return err
	}
	resp := map[string]any{"alert": a, "total": len(tl)}
	if p.Given {
		var next string
		if tl, next, err = offsetPage(r, p, tl); err != nil {
			return err
		}
		if next != "" {
			resp["next_cursor"] = next
		}
	}
	if tl == nil {
		tl = []core.AlertTimelineEntry{}
	}
	resp["timeline"] = tl
	writeJSON(w, http.StatusOK, resp)
	return nil
}

func (s *Server) ackAlert(w http.ResponseWriter, r *http.Request) error {
	m, err := s.alerts()
	if err != nil {
		return err
	}
	id := r.PathValue("alert_id")
	cur, _, err := m.Get(r.Context(), id)
	if err != nil {
		return err
	}
	if !s.alertVisible(r)(cur) {
		return core.Errorf(core.CodeNotFound, "alert %q not found", id)
	}
	if !cur.Unit.IsZero() {
		info := infoFrom(r.Context())
		if g := core.CheckStatements(info.principal.EffectiveStatements(), core.PermAlertsAck, []core.UnitID{cur.Unit}); !g.Allowed &&
			info.principal.Kind != core.PrincipalUser {
			return core.Errorf(core.CodeForbidden, "%s", g.Reason).WithDetail("permission", string(core.PermAlertsAck))
		}
	}
	a, err := m.Ack(r.Context(), id, principalString(r))
	if err != nil {
		return err
	}
	if info := infoFrom(r.Context()); info.audit != nil {
		info.audit.details = map[string]any{"alert_id": id, "rule": a.RuleID, "target": a.Target}
	}
	writeJSON(w, http.StatusOK, a)
	return nil
}

func (s *Server) listAlertRules(w http.ResponseWriter, r *http.Request) error {
	m, err := s.alerts()
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, m.Rules())
	return nil
}

func (s *Server) putAlertRule(w http.ResponseWriter, r *http.Request) error {
	m, err := s.alerts()
	if err != nil {
		return err
	}
	var o alert.RuleOverride
	if err := decodeJSON(r, &o, false); err != nil {
		return err
	}
	rule, err := m.PutRule(r.Context(), r.PathValue("name"), o)
	if err != nil {
		return err
	}
	if info := infoFrom(r.Context()); info.audit != nil {
		info.audit.details = map[string]any{"rule": rule.ID, "enabled": rule.Enabled, "severity": rule.Severity, "for": rule.For.String()}
	}
	writeJSON(w, http.StatusOK, rule)
	return nil
}

func (s *Server) listSilences(w http.ResponseWriter, r *http.Request) error {
	m, err := s.alerts()
	if err != nil {
		return err
	}
	list, err := m.Silences(r.Context(), boolParam(r, "all"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": list})
	return nil
}

// silenceRequest is POST /silences: an end time or a duration.
type silenceRequest struct {
	Match    core.SilenceMatch `json:"match"`
	EndsAt   time.Time         `json:"ends_at,omitzero"`
	Duration core.Duration     `json:"duration,omitempty"`
	Comment  string            `json:"comment,omitempty"`
}

func (s *Server) createSilence(w http.ResponseWriter, r *http.Request) error {
	m, err := s.alerts()
	if err != nil {
		return err
	}
	var req silenceRequest
	if err := decodeJSON(r, &req, false); err != nil {
		return err
	}
	if req.EndsAt.IsZero() == (req.Duration == 0) {
		return core.NewError(core.CodeInvalidArgument, "give exactly one of ends_at and duration")
	}
	// A token limited to some units may only silence those units.
	info := infoFrom(r.Context())
	if info.principal.Kind != core.PrincipalUser {
		var ids []core.UnitID
		for _, u := range req.Match.Units {
			id, err := core.ParseUnitID(u)
			if err != nil {
				return core.Errorf(core.CodeInvalidArgument, "unit %q is not a unit id", u)
			}
			ids = append(ids, id)
		}
		if len(ids) == 0 {
			ids = nil
		}
		if g := core.CheckStatements(info.principal.EffectiveStatements(), core.PermAlertsAck, ids); !g.Allowed {
			return core.Errorf(core.CodeForbidden, "%s", g.Reason).WithDetail("permission", string(core.PermAlertsAck))
		}
	}
	now := s.d.Clock.Now()
	end := req.EndsAt
	if req.Duration > 0 {
		end = now.Add(req.Duration.D())
	}
	// SPEC-0013 B5: alerts:ack silences one alert or one unit for at most
	// 24 hours; anything wider or longer is a person's decision.
	if !alert.NarrowSilence(req.Match) || end.Sub(now) > alert.MaxNarrowSilence {
		p := info.principal
		if p.Kind != core.PrincipalUser || !core.CheckStatements(p.EffectiveStatements(), core.PermAlertsRules, nil).Allowed {
			return core.NewError(core.CodeForbidden, "silencing more than one alert or one unit, or for more than 24 hours, needs a person with alerts:rules").
				WithHint("silence one unit or one alert for at most 24h, or ask a person to do it on the web page").
				WithDetail("permission", string(core.PermAlertsRules)).WithDetail("max_duration", alert.MaxNarrowSilence.String())
		}
	}
	sl, err := m.CreateSilence(r.Context(), core.Silence{Match: req.Match, EndsAt: end, Comment: req.Comment, CreatedBy: principalString(r)})
	if err != nil {
		return err
	}
	if info.audit != nil {
		info.audit.details = map[string]any{"silence_id": sl.ID, "ends_at": sl.EndsAt, "match": sl.Match}
	}
	writeJSON(w, http.StatusCreated, sl)
	return nil
}

func (s *Server) deleteSilence(w http.ResponseWriter, r *http.Request) error {
	m, err := s.alerts()
	if err != nil {
		return err
	}
	id := r.PathValue("silence_id")
	if err := m.DeleteSilence(r.Context(), id); err != nil {
		return err
	}
	if info := infoFrom(r.Context()); info.audit != nil {
		info.audit.details = map[string]any{"silence_id": id}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) getChannels(w http.ResponseWriter, r *http.Request) error {
	m, err := s.alerts()
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, m.Channels())
	return nil
}

func (s *Server) putChannels(w http.ResponseWriter, r *http.Request) error {
	m, err := s.alerts()
	if err != nil {
		return err
	}
	var doc alert.ChannelsDoc
	if err := decodeJSON(r, &doc, false); err != nil {
		return err
	}
	v, err := m.PutChannels(r.Context(), doc)
	if err != nil {
		return err
	}
	if info := infoFrom(r.Context()); info.audit != nil {
		names := make([]string, 0, len(doc.Channels))
		for _, c := range doc.Channels {
			names = append(names, c.Name)
		}
		info.audit.details = map[string]any{"channels": names}
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) getRoutes(w http.ResponseWriter, r *http.Request) error {
	m, err := s.alerts()
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, m.Routes())
	return nil
}

func (s *Server) putRoutes(w http.ResponseWriter, r *http.Request) error {
	m, err := s.alerts()
	if err != nil {
		return err
	}
	var doc alert.RoutesDoc
	if err := decodeJSON(r, &doc, false); err != nil {
		return err
	}
	v, err := m.PutRoutes(r.Context(), doc)
	if err != nil {
		return err
	}
	if info := infoFrom(r.Context()); info.audit != nil {
		info.audit.details = map[string]any{"routes": len(doc.Routes), "quiet_hours": doc.QuietHours}
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) testChannel(w http.ResponseWriter, r *http.Request) error {
	m, err := s.alerts()
	if err != nil {
		return err
	}
	res, err := m.TestChannel(r.Context(), r.PathValue("name"), principalString(r))
	if err != nil {
		return err
	}
	if info := infoFrom(r.Context()); info.audit != nil {
		info.audit.details = map[string]any{"channel": res.Channel, "ok": res.OK}
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// --- runbooks (SPEC-0007 3.6) -------------------------------------------------------

func (s *Server) listRunbooks(w http.ResponseWriter, r *http.Request) error {
	m, err := s.alerts()
	if err != nil {
		return err
	}
	list, err := m.Runbooks(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": list})
	return nil
}

func (s *Server) putRunbook(w http.ResponseWriter, r *http.Request) error {
	m, err := s.alerts()
	if err != nil {
		return err
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodeJSON(r, &body, false); err != nil {
		return err
	}
	if body.Enabled == nil {
		return core.NewError(core.CodeInvalidArgument, "enabled is required")
	}
	name := r.PathValue("name")
	if info := infoFrom(r.Context()); info.audit != nil {
		info.audit.details = map[string]any{"runbook": name, "enabled": *body.Enabled}
	}
	v, err := m.SetRunbookEnabled(r.Context(), name, *body.Enabled)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}
