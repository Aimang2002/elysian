package core

import (
	"context"
	"time"
)

// ProbeResult is the outcome of one health check.
type ProbeResult struct {
	OK       bool          `json:"ok"`
	Message  string        `json:"message,omitempty"`
	Duration time.Duration `json:"duration"`
	Time     time.Time     `json:"time"`
}

// Probe performs one health check. Check must return within ctx's deadline
// (the scheduler sets it from the spec timeout) and must clean up anything
// it started.
type Probe interface {
	Check(ctx context.Context) ProbeResult
}

// ProbeFactory builds probes of one type (tcp, http, cmd, ...). Probes are
// independent of providers: any unit can use any probe type.
//
// Contract for implementers: Validate checks only h.Config (the type
// specific keys) and returns a *ValidationError with paths relative to
// "spec.health"; New must not perform I/O.
// ProbeFields is implemented by probe factories that describe their type
// specific keys for the create/edit form: a JSON Schema "properties"
// object (field name -> schema, x-ops-* annotations allowed).
type ProbeFields interface {
	Fields() map[string]any
}

type ProbeFactory interface {
	Type() string
	Validate(h HealthSpec) error
	New(h HealthSpec) (Probe, error)
}
