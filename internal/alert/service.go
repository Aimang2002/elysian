package alert

import (
	"context"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// --- alerts -------------------------------------------------------------------------

// List returns alerts matching q, newest first, including pending ones
// (which live only in memory). Paging is left to the caller.
func (m *Manager) List(ctx context.Context, q core.AlertQuery) ([]core.Alert, error) {
	q.Limit, q.Offset = 0, 0
	wantPending := len(q.States) == 0
	for _, s := range q.States {
		if s == core.AlertPending || s == "active" {
			wantPending = true
		}
	}
	stored, err := m.opts.Store.ListAlerts(ctx, q)
	if err != nil {
		return nil, err
	}
	if !wantPending {
		return stored, nil
	}
	in := func(list []string, v string) bool { return len(list) == 0 || slices.Contains(list, v) }
	m.mu.Lock()
	for _, a := range m.snapAlert {
		if a.State != core.AlertPending {
			continue
		}
		if (len(q.Severities) == 0 || slices.Contains(q.Severities, a.Severity)) && in(q.Rules, a.RuleID) && in(q.Units, a.Unit.String()) {
			stored = append(stored, a)
		}
	}
	m.mu.Unlock()
	sort.SliceStable(stored, func(i, j int) bool { return stored[i].StartsAt.After(stored[j].StartsAt) })
	return stored, nil
}

// Active returns the active alerts (pending, firing, acknowledged).
func (m *Manager) Active() []core.Alert {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.snapAlert)
}

// Get returns an alert with its timeline.
func (m *Manager) Get(ctx context.Context, id string) (core.Alert, []core.AlertTimelineEntry, error) {
	m.mu.Lock()
	for _, a := range m.snapAlert {
		if a.ID == id && a.State == core.AlertPending {
			m.mu.Unlock()
			return a, []core.AlertTimelineEntry{{AlertID: id, Time: a.StartsAt, Kind: core.TimelinePending, Detail: a.Summary}}, nil
		}
	}
	m.mu.Unlock()
	a, err := m.opts.Store.GetAlert(ctx, id)
	if err != nil {
		return core.Alert{}, nil, err
	}
	tl, err := m.opts.Store.AlertTimeline(ctx, id)
	if err != nil {
		return core.Alert{}, nil, err
	}
	return *a, tl, nil
}

// --- rules ------------------------------------------------------------------------------

// RulesView is GET /alert-rules.
type RulesView struct {
	Items []core.AlertRule `json:"items"`
	// Problems name rule files that were skipped.
	Problems []string `json:"problems"`
}

// Rules returns the effective rules.
func (m *Manager) Rules() RulesView {
	m.mu.Lock()
	defer m.mu.Unlock()
	probs := m.snapProbs
	if probs == nil {
		probs = []string{}
	}
	items := slices.Clone(m.snapRules)
	for i := range items {
		if hr, ok := m.evals[items[i].Kind].(*hostRule); ok {
			items[i].NotApplicable = hr.notApplicable()
		}
	}
	return RulesView{Items: items, Problems: probs}
}

// PutRule changes a built-in rule (enabled, severity, for, params) and
// writes the difference from its default to alerts.d/<name>.yaml.
func (m *Manager) PutRule(ctx context.Context, name string, o RuleOverride) (core.AlertRule, error) {
	var out core.AlertRule
	var opErr error
	err := m.do(ctx, func(now time.Time) {
		cur, ok := m.rule(name)
		if !ok {
			opErr = core.Errorf(core.CodeNotFound, "alert rule %q not found", name)
			return
		}
		next, err := applyOverride(cur, o)
		if err != nil {
			opErr = err
			return
		}
		var def core.AlertRule
		for _, r := range BuiltinRules(m.opts.Home) {
			if r.ID == name {
				def = r
			}
		}
		if err := saveRuleOverride(m.opts.Home, name, diffOverride(def, next)); err != nil {
			opErr = err
			return
		}
		for i := range m.rules {
			if m.rules[i].ID == name {
				m.rules[i] = next
			}
		}
		m.resyncRule(ctx, next, now)
		m.sweep(ctx, now)
		out = next
	})
	if err != nil {
		return core.AlertRule{}, err
	}
	return out, opErr
}

// --- silences -------------------------------------------------------------------------

// Silences returns the silences that have not ended (all: also ended ones).
func (m *Manager) Silences(ctx context.Context, all bool) ([]core.Silence, error) {
	list, err := m.opts.Store.ListSilences(ctx)
	if err != nil {
		return nil, err
	}
	now := m.opts.Clock.Now()
	if !all {
		list = slices.DeleteFunc(list, func(s core.Silence) bool { return !s.EndsAt.After(now) })
	}
	return list, nil
}

// CreateSilence adds a silence; it needs at least one matcher and must end
// in the future (within 90 days).
// MaxNarrowSilence is the longest silence alerts:ack alone may create
// (SPEC-0013 B5).
const MaxNarrowSilence = 24 * time.Hour

// NarrowSilence reports whether a silence covers one unit or one alert
// (SPEC-0013 B5): exactly one unit (rules may narrow it further), or
// exactly one rule whose alerts are not per unit (a host rule, the
// manager, a disk), optionally with one provider. Anything wider (all
// units of a rule, a provider, a severity) needs alerts:rules and a
// person.
func NarrowSilence(m core.SilenceMatch) bool {
	if len(m.Severities) > 0 {
		return false
	}
	if len(m.Units) == 1 && len(m.Providers) == 0 {
		return true
	}
	return len(m.Units) == 0 && len(m.Rules) == 1 && len(m.Providers) <= 1 &&
		!unitRuleKind(m.Rules[0]) && m.Rules[0] != RuleAccessPathDegraded
}

func (m *Manager) CreateSilence(ctx context.Context, s core.Silence) (core.Silence, error) {
	if len(s.Match.Units)+len(s.Match.Providers)+len(s.Match.Rules)+len(s.Match.Severities) == 0 {
		return core.Silence{}, core.NewError(core.CodeInvalidArgument, "a silence needs at least one matcher (units, providers, rules or severities)")
	}
	for _, sev := range s.Match.Severities {
		if !sev.Valid() {
			return core.Silence{}, core.Errorf(core.CodeInvalidArgument, "unknown severity %q", sev)
		}
	}
	for _, u := range s.Match.Units {
		if _, err := core.ParseUnitID(u); err != nil {
			return core.Silence{}, core.Errorf(core.CodeInvalidArgument, "unit %q is not a unit id", u)
		}
	}
	if len(s.Comment) > 500 {
		return core.Silence{}, core.NewError(core.CodeInvalidArgument, "comment is longer than 500 characters")
	}
	var opErr error
	err := m.do(ctx, func(now time.Time) {
		if s.StartsAt.IsZero() || s.StartsAt.Before(now) {
			s.StartsAt = now
		}
		if !s.EndsAt.After(now) || s.EndsAt.Sub(now) > 90*24*time.Hour || !s.EndsAt.After(s.StartsAt) {
			opErr = core.NewError(core.CodeInvalidArgument, "ends_at must be in the future, within 90 days")
			return
		}
		s.ID = newID("si_")
		if err := m.opts.Store.SaveSilence(ctx, s); err != nil {
			opErr = err
			return
		}
		m.silences = append(m.silences, s)
		m.sweep(ctx, now)
	})
	if err != nil {
		return core.Silence{}, err
	}
	return s, opErr
}

// DeleteSilence ends a silence at once.
func (m *Manager) DeleteSilence(ctx context.Context, id string) error {
	var opErr error
	err := m.do(ctx, func(now time.Time) {
		if err := m.opts.Store.DeleteSilence(ctx, id); err != nil {
			opErr = err
			return
		}
		m.silences = slices.DeleteFunc(m.silences, func(s core.Silence) bool { return s.ID == id })
		m.sweep(ctx, now)
	})
	if err != nil {
		return err
	}
	return opErr
}

// --- channels and routes --------------------------------------------------------------

// ChannelView is a channel as the API shows it: the configuration (secret
// references only), whether its secret is configured, whether it can be
// used now and its latest delivery.
type ChannelView struct {
	core.ChannelConfig
	// SecretConfigured is nil when the channel has no secret_ref.
	SecretConfigured  *bool         `json:"secret_configured,omitempty"`
	Available         bool          `json:"available"`
	UnavailableReason string        `json:"unavailable_reason,omitempty"`
	Status            ChannelStatus `json:"status"`
}

// ChannelsView is GET /notify/channels.
type ChannelsView struct {
	PublicURL    string        `json:"public_url"`
	SentinelNote string        `json:"sentinel_note"`
	Channels     []ChannelView `json:"channels"`
	Kinds        []string      `json:"kinds"`
	// SecretsProblem explains a secrets file that cannot be used.
	SecretsProblem string `json:"secrets_problem,omitempty"`
	// ConfigProblem explains a notify.yaml that could not be read (the
	// defaults are in use).
	ConfigProblem string `json:"config_problem,omitempty"`
}

// ChannelsDoc is PUT /notify/channels.
type ChannelsDoc struct {
	PublicURL    string               `json:"public_url"`
	SentinelNote string               `json:"sentinel_note"`
	Channels     []core.ChannelConfig `json:"channels"`
}

// RouteWarning flags a route problem (critical_single_channel: a route for
// critical alerts has fewer than two available channels).
type RouteWarning struct {
	Route     string `json:"route"`
	Code      string `json:"code"`
	Available int    `json:"available"`
}

// RoutesView is GET /notify/routes.
type RoutesView struct {
	Routes     []core.Route   `json:"routes"`
	QuietHours QuietHours     `json:"quiet_hours"`
	Warnings   []RouteWarning `json:"warnings"`
	TimeZone   string         `json:"time_zone"`
}

// RoutesDoc is PUT /notify/routes.
type RoutesDoc struct {
	Routes     []core.Route `json:"routes"`
	QuietHours QuietHours   `json:"quiet_hours"`
}

func (m *Manager) cfgCopy() (NotifyConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapCfg, m.snapErr
}

func (m *Manager) kinds() map[string]core.NotifierFactory {
	out := map[string]core.NotifierFactory{}
	for _, n := range m.opts.Notifiers.Names() {
		f, _ := m.opts.Notifiers.Get(n)
		out[n] = f
	}
	return out
}

func (m *Manager) channelViews(cfg NotifyConfig) ([]ChannelView, string) {
	var refs []string
	for _, c := range cfg.Channels {
		if c.SecretRef != "" {
			refs = append(refs, c.SecretRef)
		}
	}
	configured := map[string]bool{}
	problem := ""
	if m.opts.Secrets != nil {
		got, err := m.opts.Secrets.Configured(refs...)
		configured = got
		if err != nil {
			problem = err.Error()
		}
	}
	out := make([]ChannelView, 0, len(cfg.Channels))
	m.chMu.Lock()
	status := make(map[string]ChannelStatus, len(m.chStatus))
	for k, v := range m.chStatus {
		status[k] = v
	}
	m.chMu.Unlock()
	for _, c := range cfg.Channels {
		v := ChannelView{ChannelConfig: c, Status: status[c.Name]}
		if c.SecretRef != "" {
			ok := configured[c.SecretRef]
			v.SecretConfigured = &ok
		}
		v.Available, v.UnavailableReason = m.available(c)
		out = append(out, v)
	}
	return out, problem
}

// Channels returns the channels without secrets.
func (m *Manager) Channels() ChannelsView {
	cfg, cfgErr := m.cfgCopy()
	chans, problem := m.channelViews(cfg)
	v := ChannelsView{PublicURL: cfg.PublicURL, SentinelNote: cfg.SentinelNote, Channels: chans, Kinds: m.opts.Notifiers.Names(),
		SecretsProblem: problem}
	if cfgErr != nil {
		v.ConfigProblem = cfgErr.Error()
	}
	return v
}

// PutChannels replaces the channels, the public URL and the sentinel note.
func (m *Manager) PutChannels(ctx context.Context, doc ChannelsDoc) (ChannelsView, error) {
	var opErr error
	err := m.do(ctx, func(time.Time) {
		next := m.cfg
		next.PublicURL = strings.TrimRight(doc.PublicURL, "/")
		next.SentinelNote = doc.SentinelNote
		next.Channels = doc.Channels
		if next.Channels == nil {
			next.Channels = []core.ChannelConfig{}
		}
		if err := validateNotify(next, m.kinds(), true); err != nil {
			opErr = err
			return
		}
		if err := saveNotifyConfig(m.opts.Home, next); err != nil {
			opErr = err
			return
		}
		m.cfg, m.cfgErr = next, nil
	})
	if err != nil {
		return ChannelsView{}, err
	}
	if opErr != nil {
		return ChannelsView{}, opErr
	}
	return m.Channels(), nil
}

// Routes returns the routes, quiet hours and warnings.
func (m *Manager) Routes() RoutesView {
	cfg, _ := m.cfgCopy()
	chans, _ := m.channelViews(cfg)
	avail := map[string]bool{}
	for _, c := range chans {
		avail[c.Name] = c.Available
	}
	warnings := []RouteWarning{}
	for _, r := range cfg.Routes {
		if len(r.Match.Severities) > 0 && !slices.Contains(r.Match.Severities, core.SeverityCritical) {
			continue
		}
		if len(r.Match.Rules) > 0 || len(r.Match.Units) > 0 || len(r.Match.Providers) > 0 {
			continue // a narrow route; the general critical route is what counts
		}
		n := 0
		for _, c := range r.Channels {
			if avail[c] {
				n++
			}
		}
		if n < 2 {
			warnings = append(warnings, RouteWarning{Route: r.Name, Code: "critical_single_channel", Available: n})
		}
	}
	return RoutesView{Routes: cfg.Routes, QuietHours: cfg.QuietHours, Warnings: warnings, TimeZone: m.opts.Clock.Now().In(m.opts.Location).Format("MST -07:00")}
}

// PutRoutes replaces the routes and the quiet hours.
func (m *Manager) PutRoutes(ctx context.Context, doc RoutesDoc) (RoutesView, error) {
	var opErr error
	err := m.do(ctx, func(time.Time) {
		next := m.cfg
		next.Routes, next.QuietHours = doc.Routes, doc.QuietHours
		if next.Routes == nil {
			next.Routes = []core.Route{}
		}
		if err := validateNotify(next, m.kinds(), false); err != nil {
			opErr = err
			return
		}
		if err := saveNotifyConfig(m.opts.Home, next); err != nil {
			opErr = err
			return
		}
		m.cfg, m.cfgErr = next, nil
	})
	if err != nil {
		return RoutesView{}, err
	}
	if opErr != nil {
		return RoutesView{}, opErr
	}
	return m.Routes(), nil
}

// TestResult is the outcome of POST /notify/channels/{name}/test.
type TestResult struct {
	Channel    string `json:"channel"`
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	Reason     string `json:"reason,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

// TestChannel sends one test message right away (one attempt, no
// coalescing, quiet hours ignored) and records the result.
func (m *Manager) TestChannel(ctx context.Context, name, actor string) (TestResult, error) {
	cfg, _ := m.cfgCopy()
	var ch core.ChannelConfig
	found := false
	for _, c := range cfg.Channels {
		if c.Name == name {
			ch, found = c, true
		}
	}
	if !found {
		return TestResult{}, core.Errorf(core.CodeNotFound, "channel %q not found", name)
	}
	res := TestResult{Channel: name}
	if ok, why := m.available(ch); !ok {
		res.Reason = why
		res.Error = "channel not available: " + why
		return res, nil
	}
	f, _ := m.opts.Notifiers.Get(ch.Type)
	n, err := f.New(ch, m.opts.Secrets)
	if err != nil {
		res.Error = err.Error()
		return res, nil
	}
	now := m.opts.Clock.Now()
	msg := core.Message{Title: "🔔 测试 · Elysian 通知渠道 " + name,
		Body: "这是一条测试消息，由 " + actor + " 发送。\n" + now.In(m.opts.Location).Format(timeLayout), Severity: core.SeverityInfo, Time: now,
		Labels: map[string]string{"rule": RuleTest}}
	if cfg.PublicURL != "" {
		msg.Links = []core.Link{{Title: "面板", URL: cfg.PublicURL + "/settings"}}
	}
	start := time.Now()
	err = m.send(ctx, n, msg, 0)
	res.DurationMS = time.Since(start).Milliseconds()
	m.recordResult(ctx, name, err, m.opts.Clock.Now())
	if err != nil {
		res.Error = err.Error()
		if m.opts.Bus != nil {
			m.opts.Bus.Publish(core.Event{Type: core.EventNotifyFailed, Data: map[string]any{"channel": name, "error": err.Error(), "test": true}})
		}
		return res, nil
	}
	res.OK = true
	return res, nil
}
