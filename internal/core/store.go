package core

import (
	"context"
	"time"
)

// SpecChangeKind classifies a change of the spec set.
type SpecChangeKind string

// Spec change kinds.
const (
	SpecAdded   SpecChangeKind = "added"
	SpecUpdated SpecChangeKind = "updated"
	SpecRemoved SpecChangeKind = "removed"
	// SpecInvalid reports a file that failed validation; the previously
	// loaded units of that file stay in effect.
	SpecInvalid SpecChangeKind = "invalid"
	// SpecProblemsChanged reports that the set of failing sources changed
	// in either direction (new problem, fixed file, removed file); Problems
	// holds the complete new set, possibly empty.
	SpecProblemsChanged SpecChangeKind = "problems_changed"
)

// SpecChange is one change delivered by SpecStore.Watch.
type SpecChange struct {
	Kind SpecChangeKind `json:"kind"`
	Unit Unit           `json:"unit,omitzero"`
	// Problem is set for SpecInvalid.
	Problem *SpecProblem `json:"problem,omitempty"`
	// Problems is set for SpecProblemsChanged.
	Problems []SpecProblem `json:"problems,omitempty"`
}

// SpecProblem is a file in units.d that cannot be loaded.
type SpecProblem struct {
	File   string       `json:"file"`
	Errors []FieldError `json:"errors"`
	Time   time.Time    `json:"time"`
}

// SpecValidator validates one unit in the context of the full set it would
// become part of (needed for dependency checks).
type SpecValidator interface {
	ValidateUnit(u Unit, set []Unit) error
}

// SpecStore persists unit specs (the desired state).
//
// Contract for implementers: Put and Delete are atomic (readers see the old
// or the new content, never a partial write) and run the same validation as
// loading; an invalid source never replaces the last valid units; Watch
// delivers changes made through the store and by external edits alike.
type SpecStore interface {
	// List returns the currently valid units sorted by name.
	List(ctx context.Context) ([]Unit, error)
	// Get returns one unit by name.
	Get(ctx context.Context, name string) (Unit, error)
	// Put creates or replaces a unit after validation.
	Put(ctx context.Context, u Unit) error
	// Delete removes a unit.
	Delete(ctx context.Context, name string) error
	// Check runs the validation Put would run, without writing.
	Check(ctx context.Context, u Unit) error
	// CheckDelete reports whether Delete would be refused (unknown unit,
	// dependents, broken file), without changing anything.
	CheckDelete(ctx context.Context, name string) error
	// Problems lists sources that currently fail to load.
	Problems(ctx context.Context) []SpecProblem
	// Watch delivers changes until ctx is done.
	Watch(ctx context.Context) (<-chan SpecChange, error)
}

// EventQuery filters persisted events. Results are in ascending id order,
// or descending when Desc is set (then BeforeID pages backwards).
type EventQuery struct {
	Unit     UnitID
	Types    []EventType
	AfterID  uint64
	BeforeID uint64
	Desc     bool
	Limit    int
	// Offset skips that many matching events (page by number, SPEC-0010);
	// it is used instead of AfterID/BeforeID, never with them.
	Offset int
}

// EventLog persists events.
type EventLog interface {
	AppendEvents(ctx context.Context, events []Event) error
	ListEvents(ctx context.Context, q EventQuery) ([]Event, error)
	// CountEvents counts the events matching q's Unit and Types; the
	// paging fields (AfterID, BeforeID, Offset, Limit) are ignored.
	CountEvents(ctx context.Context, q EventQuery) (int, error)
	LastEventID(ctx context.Context) (uint64, error)
}

// JobQuery filters persisted jobs (newest first). BeforeCreated and
// BeforeID page backwards from a previous result.
type JobQuery struct {
	Unit          UnitID
	States        []JobState
	BeforeCreated time.Time
	BeforeID      string
	Limit         int
	// Offset skips that many matching jobs (page by number, SPEC-0010);
	// it is used instead of BeforeCreated/BeforeID, never with them.
	Offset int
}

// IdempotencyRecord binds an idempotency key to the job it created.
type IdempotencyRecord struct {
	PrincipalID string
	Key         string
	RequestHash string
	JobID       string
	ExpiresAt   time.Time
}

// JobStore persists jobs and idempotency keys.
type JobStore interface {
	SaveJob(ctx context.Context, j *Job) error
	GetJob(ctx context.Context, id string) (*Job, error)
	ListJobs(ctx context.Context, q JobQuery) ([]*Job, error)
	// CountJobs counts the jobs matching q's Unit and States; the paging
	// fields are ignored.
	CountJobs(ctx context.Context, q JobQuery) (int, error)
	// ReserveIdempotencyKey atomically stores rec unless a live record for
	// the same principal and key exists, in which case that record is
	// returned with created=false.
	ReserveIdempotencyKey(ctx context.Context, rec IdempotencyRecord) (existing IdempotencyRecord, created bool, err error)
	// ReleaseIdempotencyKey removes a reservation whose job was never
	// created (for example because the submission was rejected).
	ReleaseIdempotencyKey(ctx context.Context, principalID, key string) error
	// LookupIdempotencyKey returns the live record for principal and key,
	// if any, without reserving anything.
	LookupIdempotencyKey(ctx context.Context, principalID, key string) (IdempotencyRecord, bool, error)
}

// AuditEntry is one audit record: who did what to which targets, why, and
// what the policy and the execution said.
type AuditEntry struct {
	ID        int64          `json:"id"`
	Time      time.Time      `json:"time"`
	Principal Principal      `json:"principal"`
	Action    string         `json:"action"`
	Targets   []UnitID       `json:"targets,omitempty"`
	Reason    string         `json:"reason,omitempty"`
	Decision  Effect         `json:"decision,omitempty"`
	Result    string         `json:"result"`
	JobID     string         `json:"job_id,omitempty"`
	RequestID string         `json:"request_id,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
}

// AuditQuery filters audit records (newest first; BeforeID pages).
type AuditQuery struct {
	PrincipalID string
	Unit        UnitID
	JobID       string
	// Chain matches any member of the principal chain ("agent:a_1").
	Chain    string
	BeforeID int64
	Limit    int
	// Offset skips that many matching records (page by number,
	// SPEC-0010); it is used instead of BeforeID, never with it.
	Offset int
}

// AuditLog persists audit records.
type AuditLog interface {
	AppendAudit(ctx context.Context, e AuditEntry) error
	ListAudit(ctx context.Context, q AuditQuery) ([]AuditEntry, error)
	// CountAudit counts the records matching q's filters; the paging
	// fields (BeforeID, Offset, Limit) are ignored.
	CountAudit(ctx context.Context, q AuditQuery) (int, error)
}

// BootUnit records how a unit came up during a boot session.
type BootUnit struct {
	Unit UnitID `json:"unit"`
	// StartedAt is when its boot.start step started it.
	StartedAt time.Time `json:"started_at,omitzero"`
	ReadyAt   time.Time `json:"ready_at,omitzero"`
	// Outcome is "ready", "failed" or "pending".
	Outcome string `json:"outcome"`
	// ReasonCode says why a unit is not ready (BootStartFailed,
	// BootDependencyFailed, BootNotReady); ReasonParams carry its values.
	ReasonCode   string            `json:"reason_code,omitempty"`
	ReasonParams map[string]string `json:"reason_params,omitempty"`
	// SkipCode says why the boot job did not start the unit (the step's
	// skip code, or BootNotInJob); empty when it did.
	SkipCode string `json:"skip_code,omitempty"`
}

// Stable reasons a unit is not ready after a boot.
const (
	BootStartFailed      = "start_failed"      // error
	BootDependencyFailed = "dependency_failed" // unit
	BootNotReady         = "not_ready"         // phase, health
	BootStillStarting    = "still_starting"    // health
	BootUnstable         = "unstable"          // phase, restarts
	// BootProviderUnavailable: the unit's provider (for example the Docker
	// daemon) was still unreachable when the session settled.
	BootProviderUnavailable = "provider_unavailable" // detail
	// BootNotInJob: the unit was already up when a resumed session
	// submitted its boot.start, so no boot job started it.
	BootNotInJob = "not_in_job"
)

// BootSummary is the conclusion of a settled boot session. It is written
// once, when the session settles, and never recomputed.
type BootSummary struct {
	Total           int     `json:"total"`
	Ready           int     `json:"ready"`
	NotReady        int     `json:"not_ready"`
	DurationSeconds float64 `json:"duration_seconds"`
}

// BootProgress is the live count of an unsettled session.
type BootProgress struct {
	Ready int `json:"ready"`
	Total int `json:"total"`
}

// BootSession is one boot of the machine, identified by the kernel boot id.
type BootSession struct {
	ID string `json:"id"`
	// StartedAt is the kernel boot time.
	StartedAt time.Time `json:"started_at"`
	// DetectedAt is when the manager first saw this boot.
	DetectedAt time.Time `json:"detected_at"`
	SettledAt  time.Time `json:"settled_at,omitzero"`
	// Simulated sessions come from POST /dev/simulate-boot.
	Simulated bool `json:"simulated,omitempty"`
	// JobIDs are the session's boot.start jobs.
	JobIDs   []string      `json:"job_ids,omitempty"`
	Summary  *BootSummary  `json:"summary,omitempty"`
	Progress *BootProgress `json:"progress,omitempty"`
	Units    []BootUnit    `json:"units,omitempty"`
}

// BootStore persists boot sessions.
type BootStore interface {
	SaveBoot(ctx context.Context, b BootSession) error
	SaveBootUnit(ctx context.Context, bootID string, u BootUnit) error
	GetBoot(ctx context.Context, id string) (*BootSession, error)
	LatestBoot(ctx context.Context) (*BootSession, error)
	ListBoots(ctx context.Context, limit int) ([]BootSession, error)
}

// IntentStore persists the runtime intent of units so that a manager
// restart keeps "manually stopped" units stopped.
type IntentStore interface {
	LoadIntents(ctx context.Context) (map[UnitID]Intent, error)
	SaveIntent(ctx context.Context, id UnitID, intent Intent) error
	DeleteIntent(ctx context.Context, id UnitID) error
	// ClearIntents forgets all intents (used on a new boot, when intent is
	// reset to the spec's enabled value).
	ClearIntents(ctx context.Context) error
}

// IgnoredObject is one entry of the discovery ignore list. Entries match
// by provider and object name, so an object recreated with the same name
// stays ignored.
type IgnoredObject struct {
	Provider  string    `json:"provider"`
	Name      string    `json:"name"`
	IgnoredAt time.Time `json:"ignored_at"`
	// Actor is the principal that ignored it ("kind:id").
	Actor string `json:"ignored_by,omitempty"`
}

// IgnoreStore persists the discovery ignore list.
type IgnoreStore interface {
	ListIgnored(ctx context.Context) ([]IgnoredObject, error)
	// Ignore adds or refreshes an entry.
	Ignore(ctx context.Context, o IgnoredObject) error
	// Unignore removes an entry; removing a missing entry is not an error.
	Unignore(ctx context.Context, provider, name string) error
}

// StateStore is the runtime-state database (SQLite in M0).
type StateStore interface {
	EventLog
	JobStore
	AuditLog
	BootStore
	IntentStore
	IgnoreStore
	UserStore
	SessionStore
	TokenStore
	AgentStore
	Close() error
}
