package core

import "sort"

// Capability is one operation a unit supports. The UI renders actions from
// the capability set only, never from the provider type.
type Capability string

// Capabilities.
const (
	CapStart   Capability = "start"
	CapStop    Capability = "stop"
	CapRestart Capability = "restart"
	CapLogs    Capability = "logs"
	CapStats   Capability = "stats"
	CapSetBoot Capability = "set_boot"
	CapExec    Capability = "exec"
	CapEdit    Capability = "edit"
	CapDelete  Capability = "delete"
)

// CapabilitySet is a sorted, duplicate-free list of capabilities.
type CapabilitySet []Capability

// NewCapabilitySet builds a normalized set.
func NewCapabilitySet(caps ...Capability) CapabilitySet {
	seen := map[Capability]bool{}
	out := CapabilitySet{}
	for _, c := range caps {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Has reports whether c is in the set.
func (s CapabilitySet) Has(c Capability) bool {
	for _, x := range s {
		if x == c {
			return true
		}
	}
	return false
}

// Without returns the set minus the given capabilities.
func (s CapabilitySet) Without(caps ...Capability) CapabilitySet {
	out := CapabilitySet{}
	for _, x := range s {
		drop := false
		for _, c := range caps {
			if x == c {
				drop = true
			}
		}
		if !drop {
			out = append(out, x)
		}
	}
	return out
}

// UnitCapabilities derives the capability set of a unit managed by p from
// the optional interfaces p implements (ADR-0004), minus what p denies for
// this particular unit through CapabilityLimiter. Restart is always present
// for providers that can start and stop, because the core falls back to stop
// followed by start when p is not a Restarter.
func UnitCapabilities(p Provider, ref Ref) CapabilitySet {
	caps := []Capability{CapStart, CapStop, CapRestart, CapEdit, CapDelete}
	if _, ok := p.(Logger); ok {
		caps = append(caps, CapLogs)
	}
	if _, ok := p.(Statser); ok {
		caps = append(caps, CapStats)
	}
	if _, ok := p.(BootToggler); ok {
		caps = append(caps, CapSetBoot)
	}
	if _, ok := p.(Execer); ok {
		caps = append(caps, CapExec)
	}
	if c, ok := p.(CapabilityLimiter); ok {
		return NewCapabilitySet(caps...).Without(c.DeniedCapabilities(ref)...)
	}
	return NewCapabilitySet(caps...)
}
