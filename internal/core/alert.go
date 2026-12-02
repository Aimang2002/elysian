package core

import (
	"context"
	"time"
)

// Severity of an alert or message.
type Severity string

// Severities.
const (
	SeverityInfo     Severity = "info"
	SeverityWarning  Severity = "warning"
	SeverityCritical Severity = "critical"
)

// Valid reports whether s is one of the three severities.
func (s Severity) Valid() bool {
	return s == SeverityInfo || s == SeverityWarning || s == SeverityCritical
}

// Rank orders severities: info 1, warning 2, critical 3 (0 when invalid).
func (s Severity) Rank() int {
	switch s {
	case SeverityInfo:
		return 1
	case SeverityWarning:
		return 2
	case SeverityCritical:
		return 3
	}
	return 0
}

// Raise returns the next higher severity (critical stays critical).
func (s Severity) Raise() Severity {
	switch s {
	case SeverityInfo:
		return SeverityWarning
	case SeverityWarning, SeverityCritical:
		return SeverityCritical
	}
	return s
}

// AlertState is the lifecycle state of an alert (alerting.md 2.1).
type AlertState string

// Alert states.
const (
	AlertPending      AlertState = "pending"
	AlertFiring       AlertState = "firing"
	AlertAcknowledged AlertState = "acknowledged"
	AlertResolved     AlertState = "resolved"
)

// Active reports whether the state is pending, firing or acknowledged.
func (s AlertState) Active() bool { return s != AlertResolved && s != "" }

// AlertRule configures one evaluator instance. Built-in rules are named
// after their kind (ID == Kind); they cannot be deleted, only disabled.
type AlertRule struct {
	ID       string   `json:"name"`
	Kind     string   `json:"kind"`
	Enabled  bool     `json:"enabled"`
	Builtin  bool     `json:"builtin"`
	Severity Severity `json:"severity"`
	// For is how long the condition must hold before the alert fires
	// (0: at once).
	For Duration `json:"for"`
	// Params are the kind's own settings (disk_usage: mounts,
	// warning_percent, critical_percent; access_path_degraded:
	// ignore_proxies).
	Params map[string]any `json:"params,omitempty"`
	// Scope limits the rule to groups, tags or units; empty means all.
	Scope map[string][]string `json:"scope,omitempty"`
	// NotApplicable is set (to a reason code: no_gpu, no_gpu_metrics,
	// no_battery, unsupported_platform) when the hardware the rule watches
	// is absent: the rule raises no alert (SPEC-0008 3.4). It is computed,
	// never configured.
	NotApplicable string `json:"not_applicable,omitempty"`
}

// AlertSignal is an evaluator's statement that a condition is (Active) or
// is no longer present for a fingerprint. The alert lifecycle manager turns
// signals into pending/firing/resolved alerts.
type AlertSignal struct {
	Fingerprint string `json:"fingerprint"`
	RuleID      string `json:"rule_id"`
	Unit        UnitID `json:"unit,omitzero"`
	// Target names what the alert is about: a unit id, a provider kind, a
	// mount point, a boot id or "manager".
	Target string `json:"target"`
	Active bool   `json:"active"`
	// Severity overrides the rule's severity when set (disk_usage has two
	// levels; protected units are raised one level).
	Severity Severity `json:"severity,omitempty"`
	Summary  string   `json:"summary"`
	// ReasonCode and ReasonParams explain the condition with a stable code.
	ReasonCode   string            `json:"reason_code,omitempty"`
	ReasonParams map[string]string `json:"reason_params,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	// Renotify asks for a new notification of a firing alert when its
	// ReasonCode changes to this signal's, without a severity change
	// (power_on_battery when the battery runs low).
	Renotify bool `json:"renotify,omitempty"`
}

// AlertSuppression says why an alert is not notified on its own.
type AlertSuppression struct {
	// Code is "boot_grace" (a boot session is in progress; the boot report
	// summarizes) or "dependency" (a dependency already has a firing
	// alert, named in Unit and AlertID).
	Code    string `json:"code"`
	Unit    string `json:"unit,omitempty"`
	AlertID string `json:"alert_id,omitempty"`
}

// Alert is one alert instance.
type Alert struct {
	ID          string     `json:"id"`
	Fingerprint string     `json:"fingerprint"`
	RuleID      string     `json:"rule"`
	Unit        UnitID     `json:"unit,omitzero"`
	Target      string     `json:"target"`
	Severity    Severity   `json:"severity"`
	State       AlertState `json:"state"`
	Summary     string     `json:"summary"`
	// ReasonCode and ReasonParams are the evaluator's stable explanation.
	ReasonCode   string            `json:"reason_code,omitempty"`
	ReasonParams map[string]string `json:"reason_params,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	// StartsAt is when the condition was first seen (pending).
	StartsAt       time.Time `json:"starts_at"`
	FiredAt        time.Time `json:"fired_at,omitzero"`
	AcknowledgedAt time.Time `json:"acknowledged_at,omitzero"`
	AcknowledgedBy string    `json:"acknowledged_by,omitempty"`
	ResolvedAt     time.Time `json:"resolved_at,omitzero"`
	// LastNotifiedAt is when a notification (or a quiet-hours hold) was
	// last queued; Notifications counts the queued notifications.
	LastNotifiedAt time.Time `json:"last_notified_at,omitzero"`
	Notifications  int       `json:"notifications"`
	// Suppressed is set while the alert is not notified on its own
	// (boot grace period, dependency); SilencedBy names a matching silence.
	Suppressed *AlertSuppression `json:"suppressed,omitempty"`
	SilencedBy string            `json:"silenced_by,omitempty"`
}

// Timeline entry kinds of an alert.
const (
	TimelinePending      = "pending"
	TimelineFired        = "fired"
	TimelineNotified     = "notified"
	TimelineNotifyFailed = "notify_failed"
	TimelineHeld         = "held"       // quiet hours: kept for the morning digest
	TimelineNoChannel    = "no_channel" // no route or no available channel
	// TimelineChannelSkipped: a route's channel was not used (Channel,
	// Detail: disabled, secret_missing, dependency_down, ...).
	TimelineChannelSkipped = "channel_skipped"
	TimelineSuppressed     = "suppressed" // detail: code
	TimelineSilenced       = "silenced"   // detail: silence id
	TimelineEscalated      = "escalated"  // severity raised
	TimelineAcknowledged   = "acknowledged"
	TimelineResolved       = "resolved"
)

// AlertTimelineEntry is one step in an alert's history.
type AlertTimelineEntry struct {
	ID      int64     `json:"id"`
	AlertID string    `json:"alert_id"`
	Time    time.Time `json:"time"`
	Kind    string    `json:"kind"`
	// Channel is the notification channel (notified, notify_failed).
	Channel string `json:"channel,omitempty"`
	// Reminder: the notification repeated an earlier one; Recovery: it
	// announced the resolution.
	Reminder bool   `json:"reminder,omitempty"`
	Recovery bool   `json:"recovery,omitempty"`
	Detail   string `json:"detail,omitempty"`
	Actor    string `json:"actor,omitempty"`
}

// SilenceMatch selects alerts by unit id, provider, rule and severity;
// every non-empty list must contain the alert's value.
type SilenceMatch struct {
	Units      []string   `json:"units,omitempty"`
	Providers  []string   `json:"providers,omitempty"`
	Rules      []string   `json:"rules,omitempty"`
	Severities []Severity `json:"severities,omitempty"`
}

// Silence mutes notifications (not recording) of matching alerts until
// EndsAt.
type Silence struct {
	ID        string       `json:"id"`
	Match     SilenceMatch `json:"match"`
	StartsAt  time.Time    `json:"starts_at"`
	EndsAt    time.Time    `json:"ends_at"`
	Comment   string       `json:"comment,omitempty"`
	CreatedBy string       `json:"created_by,omitempty"`
}

// Route sends matching notifications to channels. Every non-empty match
// list must contain the alert's value; a notification goes to the union of
// the channels of all matching routes.
type Route struct {
	Name     string     `json:"name" yaml:"name"`
	Match    RouteMatch `json:"match" yaml:"match"`
	Channels []string   `json:"channels" yaml:"channels"`
}

// RouteMatch selects notifications for a route.
type RouteMatch struct {
	Severities []Severity `json:"severities,omitempty" yaml:"severities,omitempty"`
	Rules      []string   `json:"rules,omitempty" yaml:"rules,omitempty"`
	Providers  []string   `json:"providers,omitempty" yaml:"providers,omitempty"`
	Units      []string   `json:"units,omitempty" yaml:"units,omitempty"`
}

// AlertQuery filters alerts.
type AlertQuery struct {
	// States selects states; the pseudo state "active" means pending,
	// firing and acknowledged.
	States     []AlertState
	Severities []Severity
	Units      []string
	Rules      []string
	// Offset skips that many alerts (newest first); Limit caps the page.
	Offset int
	Limit  int
}

// AlertStore persists alerts (from firing on; pending alerts live only in
// memory), their timelines, silences and the alerting subsystem's small
// state (quiet-hours digest, channel results).
type AlertStore interface {
	SaveAlert(ctx context.Context, a Alert) error
	GetAlert(ctx context.Context, id string) (*Alert, error)
	ListAlerts(ctx context.Context, q AlertQuery) ([]Alert, error)
	// AlertsBetween returns alerts that fired or resolved within [from, to).
	AlertsBetween(ctx context.Context, from, to time.Time) ([]Alert, error)
	AppendAlertTimeline(ctx context.Context, e AlertTimelineEntry) error
	AlertTimeline(ctx context.Context, alertID string) ([]AlertTimelineEntry, error)
	SaveSilence(ctx context.Context, s Silence) error
	DeleteSilence(ctx context.Context, id string) error
	ListSilences(ctx context.Context) ([]Silence, error)
	GetAlertMeta(ctx context.Context, key string) (string, bool, error)
	SetAlertMeta(ctx context.Context, key, value string) error
}

// DiskUsage is one sampled file system.
type DiskUsage struct {
	// Path is the configured path; Mount is where its file system is
	// mounted when known.
	Path       string  `json:"path"`
	Mount      string  `json:"mount,omitempty"`
	TotalBytes uint64  `json:"total_bytes"`
	UsedBytes  uint64  `json:"used_bytes"`
	Percent    float64 `json:"percent"`
	// Device identifies the file system, so that two paths on one
	// partition count once.
	Device string `json:"-"`
}

// AlertEvaluator implements one kind of alert rule. It is fed events from
// the bus (it never polls) and returns signals.
//
// Contract for implementers: Evaluate must be fast and must not block; it
// may keep per-fingerprint state but must be safe for concurrent use; it
// must not send notifications or submit jobs itself. It returns a signal
// (active or not) for every target the event concerns, and nothing for
// events it does not care about.
type AlertEvaluator interface {
	Kind() string
	Evaluate(ctx context.Context, rule AlertRule, ev Event) ([]AlertSignal, error)
}

// Responder reacts to a firing alert (automatic remediation, SPEC-0007
// 3.6). Kind is the runbook action it performs ("restart", "start").
//
// Contract for implementers: act only through jobs submitted with ctx,
// which carries the alert's just-in-time principal (system:alert/<rule>,
// limited to the alert's unit and the runbook's actions), so the policy
// layer, the automation switch, cooldowns and the audit apply; return the
// submitted job (nil when nothing was submitted) or the refusal.
type Responder interface {
	Kind() string
	Respond(ctx context.Context, alert Alert, jobs JobSubmitter) (*Job, error)
}

// Timeline kinds of automatic remediation (SPEC-0007 3.6). Their detail is
// "action|attempt|attempts|job id or reason code" (and the runbook name in
// Actor's place is system:alert/<rule>).
const (
	TimelineRemediation          = "remediation"           // an action was submitted
	TimelineRemediationFailed    = "remediation_failed"    // its job failed
	TimelineRemediationRefused   = "remediation_refused"   // the policy refused it
	TimelineRemediationExhausted = "remediation_exhausted" // attempts used up, still firing
)
