// Package core is the domain layer of Operations: units, specs, status,
// capabilities, events, jobs, principals, errors and every extension-point
// interface listed in docs/architecture/overview.md section 16.
//
// core must not import any other package of this module (ADR-0004); all
// other layers depend on it. Implementations of the extension points live in
// their own packages and are assembled through Registry instances by the
// composition root (internal/app), never through package-level state.
package core
