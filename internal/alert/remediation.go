package alert

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// Automatic remediation (SPEC-0007 3.6). While an alert fires and an
// enabled runbook matches its rule and unit, the manager acts through the
// runbook's actions, one attempt at a time, each through a Responder under
// a just-in-time principal system:alert/<rule> whose only statement is
// units:control on the alert's unit, with the runbook's cooldown. The
// grant ends when the alert is acknowledged or resolves. Every attempt is
// on the timeline and notified; a failed action or attempts used up while
// the alert still fires is a critical "自动处置未能恢复". Access path units
// are never remediated.

// remediation is the state of one alert's remediation (in alert_meta, so a
// manager restart neither repeats nor forgets attempts).
type remediation struct {
	Runbook string    `json:"runbook"`
	Rule    string    `json:"rule,omitempty"` // the alert rule: the actor is system:alert/<rule>
	Unit    string    `json:"unit"`
	Attempt int       `json:"attempt"` // attempts made
	NextAt  time.Time `json:"next_at"`
	JobID   string    `json:"job_id,omitempty"` // in flight
	Done    bool      `json:"done,omitempty"`
}

// RunbookRun is a runbook's last action, for the settings page.
type RunbookRun struct {
	Time     time.Time `json:"time"`
	AlertID  string    `json:"alert_id"`
	Unit     string    `json:"unit"`
	Action   string    `json:"action"`
	Attempt  int       `json:"attempt"`
	Attempts int       `json:"attempts"`
	// Result: submitted, succeeded, failed, refused (ReasonCode says why),
	// exhausted.
	Result     string `json:"result"`
	ReasonCode string `json:"reason_code,omitempty"`
	JobID      string `json:"job_id,omitempty"`
}

const metaRemediation = "remediation:"
const metaRunbookRun = "runbook:"

// metaEpisode keeps the times of a runbook's actions on a unit: the
// attempts count per unit over EpisodeWindow, not per alert, because an
// action often resolves the alert for a moment (a restarted unit's health
// starts again) and a new alert would otherwise start the count afresh —
// the "越修越重启" loop the runbook must not become.
const metaEpisode = "remediation-unit:"

// EpisodeWindow is how long a runbook's attempts on a unit are counted
// together.
const EpisodeWindow = time.Hour

func (m *Manager) episode(ctx context.Context, book, unit string, now time.Time) []time.Time {
	v, ok, err := m.opts.Store.GetAlertMeta(ctx, metaEpisode+book+"|"+unit)
	if err != nil || !ok || v == "" {
		return nil
	}
	var all, out []time.Time
	_ = json.Unmarshal([]byte(v), &all)
	for _, t := range all {
		if now.Sub(t) < EpisodeWindow {
			out = append(out, t)
		}
	}
	return out
}

func (m *Manager) addEpisode(ctx context.Context, book, unit string, now time.Time) {
	list := append(m.episode(ctx, book, unit, now), now)
	b, _ := json.Marshal(list)
	if err := m.opts.Store.SetAlertMeta(ctx, metaEpisode+book+"|"+unit, string(b)); err != nil {
		m.log.Error("save remediation episode", "runbook", book, "unit", unit, "err", err)
	}
}

// JITPrincipal is the just-in-time grant of an alert's runbook: kind
// system, id alert/<rule>, only units:control on the alert's unit, with
// the runbook's cooldown (SPEC-0007 3.6).
func JITPrincipal(a core.Alert, b Runbook) core.Principal {
	id := core.AlertSystemPrefix + a.RuleID
	return core.Principal{Kind: core.PrincipalSystem, ID: id, Name: id, Chain: []string{"system:" + id},
		Statements: []core.Statement{{Permissions: []core.Permission{core.PermUnitsControl}, Resources: core.Resources{Units: []string{a.Unit.String()}},
			Effect: core.EffectAllow, Conditions: &core.Conditions{CooldownPerUnit: core.Duration(b.cooldown())}}}}
}

// runbookFor is the first enabled runbook matching a firing alert.
func (m *Manager) runbookFor(a *core.Alert) (Runbook, bool) {
	for _, b := range m.cfg.Runbooks {
		if b.Enabled && slices.Contains(b.Rules, a.RuleID) && b.covers(a.Unit) {
			return b, true
		}
	}
	return Runbook{}, false
}

func (m *Manager) remState(ctx context.Context, a *core.Alert) (*remediation, bool) {
	if st, ok := m.remed[a.ID]; ok {
		return st, true
	}
	v, ok, err := m.opts.Store.GetAlertMeta(ctx, metaRemediation+a.ID)
	if err != nil || !ok || v == "" {
		return nil, false
	}
	var st remediation
	if json.Unmarshal([]byte(v), &st) != nil {
		return nil, false
	}
	m.remed[a.ID] = &st
	return &st, true
}

func (m *Manager) saveRem(ctx context.Context, alertID string, st *remediation) {
	b, _ := json.Marshal(st)
	if err := m.opts.Store.SetAlertMeta(ctx, metaRemediation+alertID, string(b)); err != nil {
		m.log.Error("save remediation", "alert", alertID, "err", err)
	}
}

func (m *Manager) saveRun(ctx context.Context, book string, r RunbookRun) {
	b, _ := json.Marshal(r)
	if err := m.opts.Store.SetAlertMeta(ctx, metaRunbookRun+book, string(b)); err != nil {
		m.log.Error("save runbook run", "runbook", book, "err", err)
	}
}

// LastRuns returns each runbook's last action.
func (m *Manager) LastRuns(ctx context.Context, names []string) map[string]RunbookRun {
	out := map[string]RunbookRun{}
	for _, n := range names {
		v, ok, err := m.opts.Store.GetAlertMeta(ctx, metaRunbookRun+n)
		if err != nil || !ok || v == "" {
			continue
		}
		var r RunbookRun
		if json.Unmarshal([]byte(v), &r) == nil {
			out[n] = r
		}
	}
	return out
}

func remDetail(action string, attempt, total int, extra string) string {
	return fmt.Sprintf("%s|%d|%d|%s", action, attempt, total, extra)
}

// remediate runs due attempts (each tick).
func (m *Manager) remediate(ctx context.Context, now time.Time) {
	if m.opts.Jobs == nil || m.opts.Responders == nil {
		return
	}
	for _, fp := range m.sortedFingerprints() {
		a := m.alerts[fp]
		if a.State != core.AlertFiring || a.Unit.IsZero() {
			// The grant lives while the alert fires: acknowledged or
			// resolved alerts are left to people.
			continue
		}
		book, ok := m.runbookFor(a)
		if !ok {
			continue
		}
		st, ok := m.remState(ctx, a)
		steps := book.steps()
		if !ok {
			st = &remediation{Runbook: book.Name, Rule: a.RuleID, Unit: a.Unit.String(), NextAt: now.Add(steps[0].WaitBefore.D())}
			// Attempts already made on this unit within the episode window
			// (an earlier alert the action resolved for a moment) count.
			st.Attempt = min(len(m.episode(ctx, book.Name, st.Unit, now)), len(steps))
			if st.Attempt >= len(steps) {
				st.NextAt = now
			}
			m.remed[a.ID] = st
			m.saveRem(ctx, a.ID, st)
		}
		if st.Done || st.JobID != "" || now.Before(st.NextAt) {
			continue
		}
		jit := JITPrincipal(*a, book)
		if st.Attempt >= len(steps) {
			last := steps[len(steps)-1]
			st.Done = true
			m.saveRem(ctx, a.ID, st)
			m.timeline(ctx, core.AlertTimelineEntry{AlertID: a.ID, Time: now, Kind: core.TimelineRemediationExhausted,
				Detail: remDetail(last.Action, st.Attempt, len(steps), ""), Actor: jit.String()})
			m.saveRun(ctx, book.Name, RunbookRun{Time: now, AlertID: a.ID, Unit: a.Unit.String(), Action: last.Action, Attempt: st.Attempt,
				Attempts: len(steps), Result: "exhausted"})
			m.remediationNotice(a, book, true, fmt.Sprintf("已自动%s %d 次，仍未恢复，需要人来处理", actionWord(last.Action), st.Attempt), now)
			continue
		}
		step := steps[st.Attempt]
		st.Attempt++
		attempt := st.Attempt
		run := RunbookRun{Time: now, AlertID: a.ID, Unit: a.Unit.String(), Action: step.Action, Attempt: attempt, Attempts: len(steps)}
		refuse := func(code, msg string) {
			st.Done = true
			m.saveRem(ctx, a.ID, st)
			m.timeline(ctx, core.AlertTimelineEntry{AlertID: a.ID, Time: now, Kind: core.TimelineRemediationRefused,
				Detail: remDetail(step.Action, attempt, len(steps), code), Actor: jit.String()})
			run.Result, run.ReasonCode = "refused", code
			m.saveRun(ctx, book.Name, run)
			m.log.Warn("remediation refused", "alert", a.ID, "runbook", book.Name, "code", code, "err", msg)
		}
		// The access path is never remediated automatically (ADR-0013).
		if v, ok := m.opts.Units.Get(a.Unit); ok && v.Unit.Spec.AccessPath {
			refuse("access_path", "access path units are never remediated automatically")
			continue
		}
		r, ok := m.opts.Responders.Get(step.Action)
		if !ok {
			refuse("no_responder", "no responder for "+step.Action)
			continue
		}
		alert := *a
		alert.Labels = maps.Clone(a.Labels)
		if alert.Labels == nil {
			alert.Labels = map[string]string{}
		}
		alert.Labels["runbook"], alert.Labels["attempt"], alert.Labels["attempts"] = book.Name, strconv.Itoa(attempt), strconv.Itoa(len(steps))
		job, err := r.Respond(core.WithPrincipal(ctx, jit), alert, m.opts.Jobs)
		if err != nil || job == nil {
			code := "error"
			if ce := core.AsError(err); ce != nil {
				if rc, _ := ce.Details["reason_code"].(string); rc != "" {
					code = rc
				} else {
					code = string(ce.Code)
				}
			}
			msg := ""
			if err != nil {
				msg = err.Error()
			}
			refuse(code, msg)
			continue
		}
		st.JobID = job.ID
		m.saveRem(ctx, a.ID, st)
		m.addEpisode(ctx, book.Name, st.Unit, now)
		m.timeline(ctx, core.AlertTimelineEntry{AlertID: a.ID, Time: now, Kind: core.TimelineRemediation,
			Detail: remDetail(step.Action, attempt, len(steps), job.ID), Actor: jit.String()})
		run.Result, run.JobID = "submitted", job.ID
		m.saveRun(ctx, book.Name, run)
		m.remediationNotice(a, book, false, fmt.Sprintf("自动%s（第 %d 次，共 %d 次）", actionWord(step.Action), attempt, len(steps)), now)
	}
}

// onJobFinished follows a remediation's job: a failure is "未能恢复"; a
// success waits for the next attempt's time (the alert resolves by
// itself when the unit recovered).
func (m *Manager) onJobFinished(ctx context.Context, ev core.Event, now time.Time) {
	if ev.JobID == "" {
		return
	}
	for id, st := range m.remed {
		if st.JobID != ev.JobID {
			continue
		}
		state, _ := ev.Data["state"].(string)
		st.JobID = ""
		var a *core.Alert
		for _, x := range m.alerts {
			if x.ID == id {
				a = x
			}
		}
		var book Runbook
		for _, b := range m.cfg.Runbooks {
			if b.Name == st.Runbook {
				book = b
			}
		}
		steps := book.steps()
		action := ""
		if st.Attempt > 0 && st.Attempt <= len(steps) {
			action = steps[st.Attempt-1].Action
		}
		run := RunbookRun{Time: now, AlertID: id, Unit: st.Unit, Action: action, Attempt: st.Attempt, Attempts: len(steps), JobID: ev.JobID}
		rule := st.Rule
		if rule == "" && a != nil { // state saved before the rule was recorded
			rule = a.RuleID
		}
		if state != string(core.JobSucceeded) {
			st.Done = true
			m.saveRem(ctx, id, st)
			m.timeline(ctx, core.AlertTimelineEntry{AlertID: id, Time: now, Kind: core.TimelineRemediationFailed,
				Detail: remDetail(action, st.Attempt, len(steps), ev.JobID), Actor: "system:" + core.AlertSystemPrefix + rule})
			run.Result = "failed"
			m.saveRun(ctx, st.Runbook, run)
			if a != nil {
				m.remediationNotice(a, book, true, fmt.Sprintf("自动%s失败（第 %d 次，共 %d 次），需要人来处理", actionWord(action), st.Attempt, len(steps)), now)
			}
			return
		}
		run.Result = "succeeded"
		m.saveRun(ctx, st.Runbook, run)
		// Next attempt (or the verdict) after the next wait, and never
		// sooner than the cooldown.
		wait := book.cooldown()
		if st.Attempt < len(steps) && steps[st.Attempt].WaitBefore.D() > wait {
			wait = steps[st.Attempt].WaitBefore.D()
		}
		if st.Attempt >= len(steps) {
			wait = max(book.cooldown()/2, 2*time.Minute)
			if len(steps) > 0 && steps[len(steps)-1].WaitBefore.D() > 0 {
				wait = max(steps[len(steps)-1].WaitBefore.D(), time.Minute)
			}
		}
		st.NextAt = now.Add(wait)
		m.saveRem(ctx, id, st)
		return
	}
}

func actionWord(a string) string {
	switch a {
	case "restart":
		return "重启"
	case "start":
		return "启动"
	}
	return a
}

// remediationNotice notifies about an action (the alert's routes) or, as
// critical, about a remediation that did not help.
func (m *Manager) remediationNotice(a *core.Alert, b Runbook, critical bool, what string, now time.Time) {
	sev := a.Severity
	title := "🔧 自动处置 · " + m.targetTitle(*a) + " · " + what
	if critical {
		sev = core.SeverityCritical
		title = "🔴 critical · 自动处置未能恢复 · " + m.targetTitle(*a)
	}
	body := fmt.Sprintf("告警：%s\n手册：%s\n%s", ruleTitle(a.RuleID), b.Name, what)
	msg := core.Message{Title: title, Body: body, Severity: sev, Time: now,
		Labels: map[string]string{"rule": a.RuleID, "alert_id": a.ID, "runbook": b.Name}}
	if m.cfg.PublicURL != "" {
		msg.Links = []core.Link{{Title: "告警", URL: strings.TrimRight(m.cfg.PublicURL, "/") + "/alerts/" + a.ID}}
	}
	provider := a.Unit.Provider
	chans, _ := m.routeChannels(sev, a.RuleID, provider, a.Unit.String())
	for _, ch := range chans {
		m.enqueue(ch, queued{msg: msg, refs: map[string]notifyKind{}}, now)
	}
}

// Runbooks returns the runbooks with their last action. It reads the
// loop's configuration (not the published snapshot, which a request right
// after start-up could see before the first one).
func (m *Manager) Runbooks(ctx context.Context) ([]RunbookView, error) {
	var cfg NotifyConfig
	if err := m.do(ctx, func(time.Time) {
		cfg = m.cfg
		cfg.Runbooks = slices.Clone(m.cfg.Runbooks)
	}); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(cfg.Runbooks))
	for _, b := range cfg.Runbooks {
		names = append(names, b.Name)
	}
	runs := m.LastRuns(ctx, names)
	out := make([]RunbookView, 0, len(cfg.Runbooks))
	for _, b := range cfg.Runbooks {
		v := RunbookView{Runbook: b, CooldownEffective: core.Duration(b.cooldown())}
		if r, ok := runs[b.Name]; ok {
			v.LastRun = &r
		}
		out = append(out, v)
	}
	return out, nil
}

// RunbookView is a runbook with its last run (GET /runbooks).
type RunbookView struct {
	Runbook
	CooldownEffective core.Duration `json:"cooldown_effective"`
	LastRun           *RunbookRun   `json:"last_run,omitempty"`
}

// SetRunbookEnabled turns a runbook on or off and saves notify.yaml.
func (m *Manager) SetRunbookEnabled(ctx context.Context, name string, on bool) (RunbookView, error) {
	var opErr error
	err := m.do(ctx, func(time.Time) {
		next := m.cfg
		next.Runbooks = slices.Clone(m.cfg.Runbooks)
		i := slices.IndexFunc(next.Runbooks, func(b Runbook) bool { return b.Name == name })
		if i < 0 {
			opErr = core.Errorf(core.CodeNotFound, "runbook %q not found", name)
			return
		}
		next.Runbooks[i].Enabled = on
		if err := saveNotifyConfig(m.opts.Home, next); err != nil {
			opErr = err
			return
		}
		m.cfg, m.cfgErr = next, nil
	})
	if err == nil {
		err = opErr
	}
	if err != nil {
		return RunbookView{}, err
	}
	list, _ := m.Runbooks(ctx)
	for _, v := range list {
		if v.Name == name {
			return v, nil
		}
	}
	return RunbookView{}, core.Errorf(core.CodeNotFound, "runbook %q not found", name)
}

// --- the built-in responders -----------------------------------------------------

// unitResponder runs one unit action on the alert's unit.
type unitResponder struct {
	kind   string
	action core.Action
}

// BuiltinResponders are the runbook actions: restart and start.
func BuiltinResponders() []core.Responder {
	return []core.Responder{unitResponder{"restart", core.ActionRestart}, unitResponder{"start", core.ActionStart}}
}

func (r unitResponder) Kind() string { return r.kind }

func (r unitResponder) Respond(ctx context.Context, a core.Alert, jobs core.JobSubmitter) (*core.Job, error) {
	if a.Unit.IsZero() {
		return nil, core.NewError(core.CodeInvalidArgument, "the alert names no unit")
	}
	params := map[string]string{"runbook": a.Labels["runbook"], "rule": a.RuleID, "alert_id": a.ID,
		"attempt": a.Labels["attempt"], "attempts": a.Labels["attempts"]}
	return jobs.Submit(ctx, core.JobRequest{Action: r.action, Targets: []core.UnitID{a.Unit},
		Reason:     fmt.Sprintf("runbook %s for alert %s (%s), attempt %s of %s", params["runbook"], a.ID, a.RuleID, params["attempt"], params["attempts"]),
		ReasonCode: core.ReasonRemediation, ReasonParams: params})
}
