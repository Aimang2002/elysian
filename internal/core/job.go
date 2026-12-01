package core

import (
	"context"
	"time"
)

// Action names a change operation. Actions are the unit of policy decisions
// and audit records.
type Action string

// Unit actions executed by the job engine in M0. WP2 adds spec actions
// (apply, delete) as additional step executors.
const (
	ActionStart   Action = "unit.start"
	ActionStop    Action = "unit.stop"
	ActionRestart Action = "unit.restart"
	ActionApply   Action = "unit.apply"
	ActionDelete  Action = "unit.delete"
	ActionEnable  Action = "unit.enable"
	ActionDisable Action = "unit.disable"
	// ActionBootPush sets the external boot setting from spec.enabled;
	// ActionBootPull sets spec.enabled from the external boot setting.
	ActionBootPush Action = "unit.boot_push"
	ActionBootPull Action = "unit.boot_pull"
	// ActionBootStart starts the enabled units of a new boot as one batch
	// (its steps are unit.start).
	ActionBootStart Action = "boot.start"
	// Discovered-object actions (spec 0003 A9): their steps name an
	// object, not a unit. Adopt writes a unit spec per object; ignore and
	// unignore change the ignore list.
	ActionAdopt    Action = "discovered.adopt"
	ActionIgnore   Action = "discovered.ignore"
	ActionUnignore Action = "discovered.unignore"
)

// AllActions lists every job action. Clients and tests that must cover each
// one (every action has a translated name in the web UI) range over it; a new
// action constant is added here too.
func AllActions() []Action {
	return []Action{
		ActionStart, ActionStop, ActionRestart, ActionApply, ActionDelete, ActionEnable, ActionDisable,
		ActionBootPush, ActionBootPull, ActionBootStart, ActionAdopt, ActionIgnore, ActionUnignore,
	}
}

// ObjectAction reports whether a's steps name objects instead of units.
func ObjectAction(a Action) bool {
	return a == ActionAdopt || a == ActionIgnore || a == ActionUnignore
}

// Stable error codes of object steps (JobStep.ErrorCode).
const (
	StepErrInvalidName    = "invalid_name"    // value
	StepErrDuplicate      = "duplicate"       // value
	StepErrNotFound       = "not_found"       //
	StepErrAlreadyAdopted = "already_adopted" // unit
	StepErrIgnored        = "ignored"         //
	StepErrFailed         = "failed"          //
)

// StepError is a step failure with a stable code; the engine records the
// code and params on the step besides the message.
type StepError struct {
	Code   string
	Params map[string]string
	Msg    string
}

func (e *StepError) Error() string { return e.Msg }

// Reasoned is implemented by errors that carry a stable reason code (for
// example a process that could not be started: start_failed with its
// cause); the engine records it on the failed step.
type Reasoned interface {
	Reason() (code string, params map[string]string)
}

// JobItem is one object of a discovered.* request; Spec is the unit an
// adopt step writes.
type JobItem struct {
	Object ObjectRef `json:"object"`
	Spec   *Unit     `json:"spec,omitempty"`
}

// JobState is the lifecycle state of a job.
type JobState string

// Job states. planned is only used for dry-run results, which are never
// persisted or executed.
const (
	JobPlanned         JobState = "planned"
	JobQueued          JobState = "queued"
	JobPendingApproval JobState = "pending_approval"
	JobRunning         JobState = "running"
	JobSucceeded       JobState = "succeeded"
	JobFailed          JobState = "failed"
	JobRejected        JobState = "rejected"
	JobCanceled        JobState = "canceled"
)

// Terminal reports whether no further transition happens.
func (s JobState) Terminal() bool {
	switch s {
	case JobSucceeded, JobFailed, JobRejected, JobCanceled, JobPlanned:
		return true
	}
	return false
}

// StepState is the state of one job step.
type StepState string

// Step states.
const (
	StepPending   StepState = "pending"
	StepRunning   StepState = "running"
	StepSucceeded StepState = "succeeded"
	StepFailed    StepState = "failed"
	StepSkipped   StepState = "skipped"
)

// JobReason is a stable code for reasons the system itself gives a job.
// Codes are part of the API contract: never rename or reuse one.
type JobReason string

// Stable job reason codes and their params.
const (
	ReasonAutoRepair JobReason = "auto_repair" // intent is running but the unit is stopped
	ReasonUnhealthy  JobReason = "unhealthy"   // message: the health check output
	ReasonBoot       JobReason = "boot"        // session: boot session id
	// ReasonRemediation: an alert runbook acted (SPEC-0007 3.6); params
	// runbook, rule, alert_id, attempt, attempts.
	ReasonRemediation JobReason = "remediation"
)

// Stable skip codes of job steps.
const (
	SkipAlreadyRunning   = "already_running"
	SkipAlreadyStopped   = "already_stopped"
	SkipUnsupported      = "unsupported"       // capability
	SkipDependencyFailed = "dependency_failed" // unit
	SkipInterrupted      = "interrupted"
	// SkipAccessPath: a batch or group operation leaves an access path unit
	// out (ADR-0013); it is only operated on its own page.
	SkipAccessPath = "access_path"
)

// JobSummary counts a finished job's steps.
type JobSummary struct {
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
	Skipped   int `json:"skipped"`
}

// JobRequest is what a client asks the job engine to do. The principal is
// taken from the context, never from the request.
type JobRequest struct {
	Action  Action   `json:"action"`
	Targets []UnitID `json:"targets"`
	Reason  string   `json:"reason,omitempty"`
	// ReasonCode and ReasonParams describe a system-generated reason in a
	// stable form (see the JobReason constants); Reason is the English text.
	ReasonCode   JobReason         `json:"reason_code,omitempty"`
	ReasonParams map[string]string `json:"reason_params,omitempty"`
	DryRun       bool              `json:"dry_run,omitempty"`
	// SkipSatisfied marks, when planning, the steps whose unit is already
	// in the requested state (or cannot do the action) as skipped. Batch
	// operations and boot.start set it; single-unit actions do not.
	SkipSatisfied bool `json:"-"`
	// IdempotencyKey makes resubmission safe: the same principal and key
	// return the original job instead of executing again.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	// Confirm must equal the unit name when acting on a protected unit
	// (enforced by the API layer, recorded here for audit).
	Confirm string `json:"confirm,omitempty"`
	// RequestID correlates the job with the API request that created it.
	RequestID string `json:"request_id,omitempty"`
	// Spec is the unit document for ActionApply; the target is derived
	// from it and the unit may not exist yet.
	Spec *Unit `json:"spec,omitempty"`
	// RestartAfter makes an apply job restart the unit after saving when
	// it is running ("save and restart").
	RestartAfter bool `json:"restart_after,omitempty"`
	// SetEnabled makes a start or stop job also set spec.enabled.
	SetEnabled *bool `json:"set_enabled,omitempty"`
	// Items are the objects of a discovered.* job (one step each).
	Items []JobItem `json:"items,omitempty"`
	// InitialIntent is the intent an apply job gives a unit it creates
	// (adoption: the object's state at that moment). Not part of the
	// idempotency hash: it is derived by the server, not requested.
	InitialIntent Intent `json:"initial_intent,omitempty"`
	// WithDependencies (start only) adds every unit of the targets'
	// dependency closure that is not running to the job, ordered by
	// depends_on; without it the plan only warns about them.
	WithDependencies bool `json:"with_dependencies,omitempty"`
	// WithDependents (stop only) adds every running unit that depends on
	// a target, directly or not, to the job, stopped first; without it
	// the plan only warns about them.
	WithDependents bool `json:"with_dependents,omitempty"`
	// RestoreIn (stop of an access path unit at the confirm level)
	// schedules a start from the provider's own system after that long, so
	// it happens even if the panel is stopped (ADR-0013 section 4).
	RestoreIn Duration `json:"restore_in,omitempty"`
	// PlanID is the plan of an earlier dry run this execution follows
	// (require_plan, SPEC-0007 3.1). Not part of the idempotency hash.
	PlanID string `json:"plan_id,omitempty"`
}

// PlanStep is one unit action inside a plan; steps of discovered.* jobs
// name an object instead of a unit.
type PlanStep struct {
	Unit   UnitID     `json:"unit,omitzero"`
	Object *ObjectRef `json:"object,omitempty"`
	Action Action     `json:"action"`
	// WaitFor lists units of earlier layers this step waits on, with the
	// condition to wait for.
	WaitFor []Dependency `json:"wait_for,omitempty"`
	// BlockedBy lists units of the job whose failure skips this step: its
	// dependencies when starting, its dependents when stopping.
	BlockedBy []string `json:"blocked_by,omitempty"`
	// Added says why a unit that was not a target is in the plan:
	// AddedDependency (with_dependencies) or AddedDependent
	// (with_dependents).
	Added string `json:"added,omitempty"`
}

// Why a unit was added to a plan (PlanStep.Added).
const (
	AddedDependency = "dependency"
	AddedDependent  = "dependent"
)

// Plan warning codes (PlanWarning.Code).
const (
	// WarnDependencyNotRunning: a unit in the targets' dependency closure
	// is not running and the request does not bring it along.
	WarnDependencyNotRunning = "dependency_not_running"
	// WarnDependencyNotStartable: a dependency is not running and the
	// panel cannot start it (its provider does not offer start).
	WarnDependencyNotStartable = "dependency_not_startable"
	// WarnDependencyMissing: depends_on names a unit that does not exist.
	WarnDependencyMissing = "dependency_missing"
	// WarnDependentRunning: a running unit depends on a unit being
	// stopped and the request does not stop it too.
	WarnDependentRunning = "dependent_running"
)

// PlanWarning is something the caller should know before running a plan
// that does not stop it from running.
type PlanWarning struct {
	Code string `json:"code"`
	// Unit is the unit the warning is about (the dependency or the
	// dependent); For is the planned unit that needs it or depends on it.
	Unit    string `json:"unit"`
	For     string `json:"for,omitempty"`
	Message string `json:"message"`
}

// Plan is the ordered execution plan of a job: layers run one after the
// other, steps inside a layer run in parallel.
type Plan struct {
	Layers           [][]PlanStep `json:"layers"`
	Risk             Risk         `json:"risk"`
	RequiresApproval bool         `json:"requires_approval"`
	// ConfirmRequired lists protected units whose names the caller must
	// confirm (filled in by the API layer).
	ConfirmRequired []string `json:"confirm_required,omitempty"`
	// Warnings are dependencies that are not running (starting) and
	// running dependents (stopping) the plan leaves alone.
	Warnings []PlanWarning `json:"warnings,omitempty"`
	// ID is set on a dry run's plan: an execution may name it as plan_id
	// within PlanTTL (require_plan). Hash is the plan's content hash: the
	// action, the targets after expansion, the steps, the request's
	// options and each unit's state version.
	ID   string `json:"id,omitempty"`
	Hash string `json:"hash,omitempty"`
}

// JobStep records the execution of one plan step.
type JobStep struct {
	Unit   UnitID     `json:"unit,omitzero"`
	Object *ObjectRef `json:"object,omitempty"`
	// Spec is the unit a discovered.adopt step writes.
	Spec   *Unit     `json:"spec,omitempty"`
	Action Action    `json:"action"`
	Layer  int       `json:"layer"`
	State  StepState `json:"state"`
	Error  string    `json:"error,omitempty"`
	// ErrorCode / ErrorParams: a failed object step's stable reason
	// (StepErr* constants).
	ErrorCode   string            `json:"error_code,omitempty"`
	ErrorParams map[string]string `json:"error_params,omitempty"`
	// SkipCode says why a skipped step did not run (see the SkipX
	// constants); SkipParams carry its values.
	SkipCode   string            `json:"skip_code,omitempty"`
	SkipParams map[string]string `json:"skip_params,omitempty"`
	StartedAt  time.Time         `json:"started_at,omitzero"`
	FinishedAt time.Time         `json:"finished_at,omitzero"`
}

// Job is one asynchronous change operation. Job records double as the audit
// trail of changes.
type Job struct {
	ID      string   `json:"id"`
	Action  Action   `json:"action"`
	Targets []UnitID `json:"targets"`
	// Objects are the objects of a discovered.* job.
	Objects    []ObjectRef `json:"objects,omitempty"`
	Principal  Principal   `json:"principal"`
	Reason     string      `json:"reason,omitempty"`
	ReasonCode JobReason   `json:"reason_code,omitempty"`
	// ReasonParams are the values for ReasonCode.
	ReasonParams   map[string]string `json:"reason_params,omitempty"`
	State          JobState          `json:"state"`
	DryRun         bool              `json:"dry_run,omitempty"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	RequestID      string            `json:"request_id,omitempty"`
	Decision       *Decision         `json:"decision,omitempty"`
	Plan           *Plan             `json:"plan,omitempty"`
	Steps          []JobStep         `json:"steps,omitempty"`
	// Summary counts the steps once the job has ended.
	Summary *JobSummary `json:"summary,omitempty"`
	Error   *Error      `json:"error,omitempty"`
	// Spec is the document an apply job writes.
	Spec *Unit `json:"spec,omitempty"`
	// SpecBefore is the unit document before an apply or delete job.
	SpecBefore   *Unit `json:"spec_before,omitempty"`
	RestartAfter bool  `json:"restart_after,omitempty"`
	SetEnabled   *bool `json:"set_enabled,omitempty"`
	// InitialIntent: see JobRequest.
	InitialIntent Intent `json:"initial_intent,omitempty"`
	// WithDependencies, WithDependents: see JobRequest. Units added by
	// them are in Targets too; their plan steps say why (PlanStep.Added).
	WithDependencies bool `json:"with_dependencies,omitempty"`
	WithDependents   bool `json:"with_dependents,omitempty"`
	// RestoreIn is the requested automatic restore of a stop job.
	RestoreIn Duration `json:"restore_in,omitempty"`
	// Restore is the timer the provider created for it (a stop job of an
	// access path unit at the confirm level).
	Restore   *Restore   `json:"restore,omitempty"`
	Preflight *Preflight `json:"preflight,omitempty"`
	// PlanID is the plan_id the request named (require_plan).
	PlanID string `json:"plan_id,omitempty"`
	// ApprovalID is the approval ticket of a job that needed one
	// (SPEC-0007 3.2).
	ApprovalID string    `json:"approval_id,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	StartedAt  time.Time `json:"started_at,omitzero"`
	FinishedAt time.Time `json:"finished_at,omitzero"`
}

// JobSubmitter submits jobs. The job engine implements it; responders,
// the reconciler and API handlers depend on this interface only.
type JobSubmitter interface {
	// Submit validates, plans, authorizes and (unless dry-run or not
	// allowed) enqueues the request. The principal comes from ctx.
	Submit(ctx context.Context, req JobRequest) (*Job, error)
}
