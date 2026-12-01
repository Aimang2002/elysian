package core

import "time"

// EventType is a stable event name (docs/architecture/overview.md 9.1).
type EventType string

// Event types. Names are stable; a payload change bumps Event.Version.
const (
	EventUnitPhaseChanged  EventType = "unit.phase_changed"
	EventUnitHealthChanged EventType = "unit.health_changed"
	EventUnitSyncChanged   EventType = "unit.sync_changed"
	EventUnitSpecChanged   EventType = "unit.spec_changed"
	// EventUnitStatusChanged: other status facts changed (reason code,
	// boot setting or mismatch, attributes, capabilities).
	EventUnitStatusChanged EventType = "unit.status_changed"
	EventSpecInvalid       EventType = "spec.invalid"
	EventSpecProblems      EventType = "spec.problems_changed"
	EventJobStarted        EventType = "job.started"
	EventJobFinished       EventType = "job.finished"
	EventJobUpdated        EventType = "job.updated"
	EventGroupsChanged     EventType = "groups.changed"
	EventBootUpdated       EventType = "boot.updated"
	EventBootStarted       EventType = "boot.started"
	EventBootSettled       EventType = "boot.settled"
	EventAuthLogin         EventType = "auth.login"
	EventAuthFailed        EventType = "auth.failed"
	// EventDiscoveredChanged: the inbox changed (objects, their
	// attributes or state, provider availability); data count, providers.
	EventDiscoveredChanged EventType = "discovered.changed"
	// Alerting (SPEC-0006 3.6); data: alert id, rule, severity, target,
	// state (and code for alert.suppressed).
	EventAlertPending      EventType = "alert.pending"
	EventAlertFired        EventType = "alert.fired"
	EventAlertAcknowledged EventType = "alert.acknowledged"
	EventAlertResolved     EventType = "alert.resolved"
	EventAlertSuppressed   EventType = "alert.suppressed"
	// EventNotifyFailed: a notification failed after its retries; data
	// channel, error (never a secret), alert ids.
	EventNotifyFailed EventType = "notify.failed"
	// M5 (SPEC-0007): an approval ticket was created (data: id, job_id,
	// action, targets, reason, expires_at, night) or changed state (data:
	// id, job_id, state, result_code); the automation switch changed
	// (data: paused, by, reason).
	EventApprovalCreated   EventType = "approval.created"
	EventApprovalUpdated   EventType = "approval.updated"
	EventAutomationChanged EventType = "automation.changed"
)

// EventTypes lists every event type; SSE clients must subscribe to each
// (a test checks the frontend's list).
var EventTypes = []EventType{
	EventUnitPhaseChanged, EventUnitHealthChanged, EventUnitSyncChanged, EventUnitSpecChanged, EventUnitStatusChanged,
	EventSpecInvalid, EventSpecProblems, EventJobStarted, EventJobFinished, EventJobUpdated,
	EventGroupsChanged, EventBootUpdated, EventBootStarted, EventBootSettled, EventAuthLogin, EventAuthFailed,
	EventDiscoveredChanged,
	EventAlertPending, EventAlertFired, EventAlertAcknowledged, EventAlertResolved, EventAlertSuppressed, EventNotifyFailed,
	EventApprovalCreated, EventApprovalUpdated, EventAutomationChanged,
}

// EventVersion is the payload version of all event types defined here.
const EventVersion = 1

// Event is a state change or operation record distributed by the event bus
// to SSE, persistence, notifications and metrics.
type Event struct {
	// ID is assigned by the bus; it increases monotonically and survives
	// manager restarts (it continues from the last persisted event).
	ID      uint64    `json:"id"`
	Type    EventType `json:"type"`
	Version int       `json:"version"`
	Time    time.Time `json:"time"`
	Unit    UnitID    `json:"unit,omitzero"`
	JobID   string    `json:"job_id,omitempty"`
	// Actor is the principal that caused the event, as "kind:id".
	Actor string         `json:"actor,omitempty"`
	Data  map[string]any `json:"data,omitempty"`
}
