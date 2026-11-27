package core

import "time"

// Phase is where the unit's process/container is in its lifecycle.
type Phase string

// Phases (docs/architecture/overview.md 3.3).
const (
	PhaseUnknown  Phase = "unknown"
	PhaseStopped  Phase = "stopped"
	PhaseStarting Phase = "starting"
	PhaseRunning  Phase = "running"
	PhaseStopping Phase = "stopping"
	PhaseBackoff  Phase = "backoff"
	PhaseExited   Phase = "exited"
	PhaseFailed   Phase = "failed"
)

// Health is the result of the unit's health check.
type Health string

// Health values.
const (
	HealthDisabled Health = "disabled"
	HealthUnknown  Health = "unknown"
	// HealthStarting: checks fail but the instance is still inside the
	// health check's start_period, so failures do not count yet.
	HealthStarting  Health = "starting"
	HealthHealthy   Health = "healthy"
	HealthUnhealthy Health = "unhealthy"
)

// Intent is what the user wants the unit to be doing right now.
type Intent string

// Intent values.
const (
	IntentRunning Intent = "running"
	IntentStopped Intent = "stopped"
)

// Sync is derived from intent, phase and health; it is never assigned
// directly, only computed by ComputeSync.
type Sync string

// Sync values.
const (
	SyncOK         Sync = "ok"
	SyncConverging Sync = "converging"
	SyncDrifted    Sync = "drifted"
	SyncHeld       Sync = "held"
	// SyncUnknown: the provider cannot observe the unit right now; its
	// state is not known (not drifted, never repaired).
	SyncUnknown Sync = "unknown"
)

// Drift kinds of a drifted unit.
const (
	DriftShouldRun  = "should_run"  // should run but does not (or is unhealthy)
	DriftShouldStop = "should_stop" // runs although it should not
)

// ExitReason explains how an instance ended.
type ExitReason string

// Exit reasons. ExitUnknown is used when the manager could not observe the
// exit status, which happens for instances adopted after a manager restart
// (they are not children of the manager and cannot be waited for).
const (
	ExitCode     ExitReason = "exited"
	ExitSignaled ExitReason = "signaled"
	ExitUnknown  ExitReason = "unknown"
)

// ExitInfo describes the last exit of a unit instance. Code is nil unless
// Reason is ExitCode; Signal is set only when Reason is ExitSignaled.
type ExitInfo struct {
	Reason ExitReason `json:"reason"`
	Code   *int       `json:"code"`
	Signal string     `json:"signal,omitempty"`
	At     time.Time  `json:"at"`
}

// Success reports whether the exit is known to be a clean exit (code 0).
func (e *ExitInfo) Success() bool {
	return e != nil && e.Reason == ExitCode && e.Code != nil && *e.Code == 0
}

// Observation is what a provider reports about a unit instance.
type Observation struct {
	ID    UnitID `json:"id"`
	Phase Phase  `json:"phase"`
	// PID is the main process id, 0 when not applicable.
	PID       int       `json:"pid,omitempty"`
	StartedAt time.Time `json:"started_at,omitzero"`
	// Adopted is true when the running instance was re-adopted after a
	// manager restart instead of being started by this manager process.
	Adopted bool      `json:"adopted,omitempty"`
	Exit    *ExitInfo `json:"exit,omitempty"`
	// Restarts counts automatic restarts by the provider's restart policy.
	Restarts      int       `json:"restarts"`
	NextRestartAt time.Time `json:"next_restart_at,omitzero"`
	// Completed is true when the unit ran to successful completion and is
	// not expected to keep running (oneshot semantics).
	Completed bool `json:"completed,omitempty"`
	// RunsToCompletion is true for units expected to exit when done
	// (oneshot): they are ready only once completed, not while running.
	RunsToCompletion bool      `json:"runs_to_completion,omitempty"`
	Message          string    `json:"message,omitempty"`
	ObservedAt       time.Time `json:"observed_at"`
	// ProviderUnavailable: the provider cannot observe the unit right now
	// (the state is unknown, sync is SyncUnknown).
	ProviderUnavailable bool `json:"provider_unavailable,omitempty"`
	// ReasonCode explains the observed state with a stable code (see the
	// Reason* constants); ReasonParams carry its values. Message stays the
	// English detail.
	ReasonCode   string            `json:"reason_code,omitempty"`
	ReasonParams map[string]string `json:"reason_params,omitempty"`
	// BootSetting is the external system's own start-on-boot setting when
	// the provider mirrors spec.enabled into it (BootToggler).
	BootSetting *BootSetting `json:"boot_setting,omitempty"`
	// Attributes are display-only facts from the provider. They must
	// never contain secrets (environment, mount sources, command lines).
	// The one documented exception is a systemd unit's ExecStart, which
	// SPEC-0005 shows on the detail card and in the inbox: it comes from a
	// unit file the owner wrote and can already read.
	Attributes map[string]string `json:"attributes,omitempty"`
	// CapabilityNotes explain capabilities withheld for this unit.
	CapabilityNotes []CapabilityNote `json:"capability_notes,omitempty"`
	// Unavailable lists capabilities the current state does not allow (a
	// paused or missing container cannot start); the core removes them.
	Unavailable []Capability `json:"-"`
	// ProviderHealth is a health result the external system reports
	// itself (a container HEALTHCHECK); used when the spec has no health
	// check. Empty when there is none.
	ProviderHealth Health `json:"-"`
	// RunFingerprint identifies the process-affecting configuration the
	// running instance was started with (see ConfigFingerprinter); empty
	// when unknown or not applicable.
	RunFingerprint string `json:"-"`
}

// Stable observation reason codes.
const (
	ReasonContainerMissing  = "container_missing"  // container
	ReasonContainerPaused   = "container_paused"   //
	ReasonDockerUnavailable = "docker_unavailable" // detail
	ReasonOOMKilled         = "oom_killed"         //
	// ReasonUnitNotFound: the referenced systemd unit is not loaded and
	// has no unit file (LoadState not-found); params scope, unit.
	ReasonUnitNotFound = "unit_not_found"
	// ReasonSystemdUnavailable: the systemd manager cannot be reached on
	// the unit's bus; params scope, cause (socket_missing,
	// permission_denied, connection_refused, timeout, manager_missing,
	// disconnected, other), detail.
	ReasonSystemdUnavailable = "systemd_unavailable"
	// ReasonStartFailed: a process could not be started; params cause
	// (StartCause*), path (when known), detail (the raw error).
	ReasonStartFailed = "start_failed"
	// ReasonAccessPathLocked: closing an access path unit is refused at the
	// deployment's level (policy.access_path: locked); param level.
	ReasonAccessPathLocked = "access_path_locked"
	// ReasonAccessPathNeedsPermission: the level is confirm and the caller
	// holds no access_path:close statement; param level.
	ReasonAccessPathNeedsPermission = "access_path_needs_permission"
	// ReasonAccessPathRecoveryFailed: a watchdog restart did not recover the
	// unit within the timeout, even after a second start.
	ReasonAccessPathRecoveryFailed = "access_path_recovery_failed"
)

// Causes of start_failed (reason param "cause").
const (
	StartCauseExecutableMissing = "executable_missing"
	StartCauseNotExecutable     = "not_executable"
	StartCauseWorkdirMissing    = "workdir_missing"
	StartCausePermissionDenied  = "permission_denied"
	StartCauseOther             = "other"
)

// BootSetting describes an external start-on-boot setting.
type BootSetting struct {
	// Kind names the setting for display ("restart_policy").
	Kind string `json:"kind"`
	// Value is the current value ("unless-stopped").
	Value string `json:"value"`
	// Enabled reports whether Value starts the unit at boot.
	Enabled bool `json:"enabled"`
	// OnValue and OffValue are what turning start-on-boot on or off sets.
	OnValue  string `json:"on_value"`
	OffValue string `json:"off_value"`
}

// CapabilityNote explains why a capability is withheld.
type CapabilityNote struct {
	Capability Capability        `json:"capability"`
	Code       string            `json:"code"`
	Params     map[string]string `json:"params,omitempty"`
}

// Status is the observed state of a unit combined with health, intent and
// the derived sync.
type Status struct {
	Observation
	Health Health `json:"health"`
	// BootMismatch: spec.enabled disagrees with BootSetting.Enabled.
	BootMismatch bool `json:"boot_mismatch,omitempty"`
	// Drift tells drifted units apart (DriftShouldRun, DriftShouldStop).
	Drift string `json:"drift,omitempty"`
	// Flapping: at least the configured number of restarts within the
	// window; RecentRestarts counts them, RestartWindowSeconds is the window.
	Flapping             bool   `json:"flapping,omitempty"`
	RecentRestarts       int    `json:"recent_restarts,omitempty"`
	RestartWindowSeconds int    `json:"restart_window_seconds,omitempty"`
	HealthMessage        string `json:"health_message,omitempty"`
	Intent               Intent `json:"intent"`
	Sync                 Sync   `json:"sync"`
	// RestartRequired: the instance runs with an older process-affecting
	// configuration than the saved spec.
	RestartRequired bool `json:"restart_required"`
	// WaitingFor names the dependency the reconciler waits for before it
	// repairs this unit (not running, or not healthy when the dependency's
	// condition is healthy). Empty when it is not waiting.
	WaitingFor string `json:"waiting_for,omitempty"`
}

// SyncInput is everything ComputeSync looks at.
type SyncInput struct {
	// ProviderUnavailable: the provider cannot observe the unit.
	ProviderUnavailable bool
	Enabled             bool
	Intent              Intent
	Phase               Phase
	Health              Health
	Completed           bool
}

// ComputeSync derives sync from the three independent state dimensions:
//
//   - starting, stopping and backoff are always converging;
//   - intent running: running and healthy (or health disabled) is ok,
//     running with health unknown is converging, running and unhealthy is
//     drifted, a completed oneshot is ok, anything else is drifted;
//   - intent stopped: a running instance is drifted (it should not run);
//     otherwise held when the unit is enabled (manually paused) and ok when
//     it is not.
func ComputeSync(in SyncInput) Sync {
	if in.ProviderUnavailable {
		return SyncUnknown
	}
	switch in.Phase {
	case PhaseStarting, PhaseStopping, PhaseBackoff:
		return SyncConverging
	}
	if in.Intent == IntentRunning {
		switch {
		case in.Phase == PhaseRunning:
			switch in.Health {
			case HealthUnhealthy:
				return SyncDrifted
			case HealthUnknown, HealthStarting:
				return SyncConverging
			default:
				return SyncOK
			}
		case in.Phase == PhaseExited && in.Completed:
			return SyncOK
		default:
			return SyncDrifted
		}
	}
	if in.Phase == PhaseRunning {
		return SyncDrifted
	}
	if in.Enabled {
		return SyncHeld
	}
	return SyncOK
}

// DriftOf tells the two kinds of drift apart: a drifted unit whose
// intent is stopped runs although it should not.
func DriftOf(sync Sync, intent Intent) string {
	if sync != SyncDrifted {
		return ""
	}
	if intent == IntentStopped {
		return DriftShouldStop
	}
	return DriftShouldRun
}

// Active reports whether the phase means an instance exists or is about to.
func (p Phase) Active() bool {
	switch p {
	case PhaseStarting, PhaseRunning, PhaseStopping, PhaseBackoff:
		return true
	}
	return false
}
