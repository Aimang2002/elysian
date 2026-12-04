package core

import "time"

// StorageLevel is how much room the disk holding the panel's data
// directory has left (SPEC-0013 A5).
type StorageLevel int

// The levels, from plenty to almost none.
const (
	// StorageOK: everything is written.
	StorageOK StorageLevel = iota
	// StorageLow (less than 1 GiB or 5% available): data that can be
	// lost is no longer written (the host resource history).
	StorageLow
	// StorageCritical (less than 256 MiB available): in addition, the
	// audit keeps only refusals and failures, not successful dry runs.
	StorageCritical
)

// String returns ok, low or critical.
func (l StorageLevel) String() string {
	switch l {
	case StorageLow:
		return "low"
	case StorageCritical:
		return "critical"
	}
	return "ok"
}

// StorageStatus is the latest measurement of the data directory's disk.
type StorageStatus struct {
	Path           string       `json:"path"`
	Level          StorageLevel `json:"-"`
	AvailableBytes uint64       `json:"available_bytes"`
	TotalBytes     uint64       `json:"total_bytes"`
	CheckedAt      time.Time    `json:"checked_at"`
	// Known is false until the first successful measurement (and while
	// the disk cannot be measured): the level is then StorageOK.
	Known bool `json:"known"`
}

// StorageGuard reports the data directory's disk. Implementations are safe
// for concurrent use and never block: they return the latest measurement.
type StorageGuard interface {
	StorageStatus() StorageStatus
}

// StorageLevelOf is g's current level (StorageOK for a nil guard).
func StorageLevelOf(g StorageGuard) StorageLevel {
	if g == nil {
		return StorageOK
	}
	return g.StorageStatus().Level
}
