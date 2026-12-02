package core

import (
	"context"
	"slices"
	"time"
)

// EventHostSample carries the current values of the host sampler every
// sampling interval (SPEC-0008 3.3); data: time and values (series key ->
// number, the keys of GET /host/series). It is a transient event.
const EventHostSample EventType = "host.sample"

// TransientEventTypes are published without an id (Event.ID is 0), never
// persisted and never replayed: they only reach subscriptions whose filter
// names them, so an SSE client receives them only when it asks for them by
// type. They are not part of EventTypes (the persisted, timeline events).
var TransientEventTypes = []EventType{EventHostSample}

// Transient reports whether t is a transient event type.
func (t EventType) Transient() bool { return slices.Contains(TransientEventTypes, t) }

// HostMinute is one stored minute of host metrics: the minute's start and
// its aggregate as JSON (the host package's encoding).
type HostMinute struct {
	Minute time.Time
	Data   []byte
}

// HostMetricsStore keeps the one-minute aggregates of the host sampler
// (SPEC-0008 3.3). Implementations must accept a minute written twice (the
// later write wins) and return minutes oldest first.
type HostMetricsStore interface {
	SaveHostMinute(ctx context.Context, m HostMinute) error
	// HostMinutes returns the minutes in [from, to).
	HostMinutes(ctx context.Context, from, to time.Time) ([]HostMinute, error)
	// PruneHostMinutes deletes the minutes before t and returns how many.
	PruneHostMinutes(ctx context.Context, before time.Time) (int64, error)
}

// ProcessInfo describes a process of the host for attribution: its pid,
// its ancestors (parent first) and its cgroup v2 path ("/system.slice/
// x.service"; empty when unknown).
type ProcessInfo struct {
	PID       int
	Ancestors []int
	Cgroup    string
}

// ProcessOwner is implemented by providers that can tell whether a
// process belongs to one of their units beyond its main process tree: a
// systemd unit's control group, a container's cgroup (SPEC-0008 3.2, GPU
// memory by service). OwnsProcess must be read-only, bounded by ctx, and
// must not fail when the unit is not running (it returns false).
type ProcessOwner interface {
	OwnsProcess(ctx context.Context, ref Ref, p ProcessInfo) bool
}
