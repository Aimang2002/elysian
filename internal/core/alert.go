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

// AlertState is the lifecycle state of an alert (alerting.md 2.1).
type AlertState string

// Alert states.
const (
	AlertPending      AlertState = "pending"
	AlertFiring       AlertState = "firing"
	AlertAcknowledged AlertState = "acknowledged"
	AlertResolved     AlertState = "resolved"
)

// AlertRule configures one evaluator instance.
type AlertRule struct {
	ID       string         `json:"id"`
	Kind     string         `json:"kind"`
	Severity Severity       `json:"severity"`
	For      Duration       `json:"for"`
	Params   map[string]any `json:"params,omitempty"`
	// Scope limits the rule to groups, tags or units; empty means all.
	Scope map[string][]string `json:"scope,omitempty"`
}

// AlertSignal is an evaluator's statement that a condition is (Active) or
// is no longer present for a fingerprint. The alert lifecycle manager turns
// signals into pending/firing/resolved alerts.
type AlertSignal struct {
	Fingerprint string            `json:"fingerprint"`
	RuleID      string            `json:"rule_id"`
	Unit        UnitID            `json:"unit,omitzero"`
	Active      bool              `json:"active"`
	Summary     string            `json:"summary"`
	Labels      map[string]string `json:"labels,omitempty"`
}

// Alert is one alert instance.
type Alert struct {
	ID          string     `json:"id"`
	Fingerprint string     `json:"fingerprint"`
	RuleID      string     `json:"rule_id"`
	Unit        UnitID     `json:"unit,omitzero"`
	Severity    Severity   `json:"severity"`
	State       AlertState `json:"state"`
	Summary     string     `json:"summary"`
	StartsAt    time.Time  `json:"starts_at"`
	ResolvedAt  time.Time  `json:"resolved_at,omitzero"`
}

// AlertEvaluator implements one kind of alert rule. It is fed every event
// from the bus (it never polls) and returns signals.
//
// Contract for implementers: Evaluate must be fast and must not block; it
// may keep per-fingerprint state but must be safe for concurrent use; it
// must not send notifications or submit jobs itself.
type AlertEvaluator interface {
	Kind() string
	Evaluate(ctx context.Context, rule AlertRule, ev Event) ([]AlertSignal, error)
}

// Responder reacts to a firing alert (automatic remediation, M6). It acts
// only through jobs, under its own principal (taken from ctx), so that the
// policy layer, guard rails and audit apply.
type Responder interface {
	Kind() string
	Respond(ctx context.Context, alert Alert, jobs JobSubmitter) error
}
