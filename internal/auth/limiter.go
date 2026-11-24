package auth

import (
	"sync"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// Limiter counts failed logins per source address. After Threshold
// failures within Window the source is locked for LockFor.
type Limiter struct {
	clock     core.Clock
	threshold int
	window    time.Duration
	lockFor   time.Duration

	mu      sync.Mutex
	entries map[string]*limitEntry
}

type limitEntry struct {
	fails       int
	first       time.Time
	lockedUntil time.Time
}

// NewLimiter creates a limiter (threshold 5, lock 5 minutes per the spec).
func NewLimiter(clock core.Clock, threshold int, window, lockFor time.Duration) *Limiter {
	return &Limiter{clock: clock, threshold: threshold, window: window, lockFor: lockFor, entries: map[string]*limitEntry{}}
}

// Locked reports whether source is locked and until when.
func (l *Limiter) Locked(source string) (time.Time, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[source]
	now := l.clock.Now()
	if !ok || !now.Before(e.lockedUntil) {
		return time.Time{}, false
	}
	return e.lockedUntil, true
}

// Fail records a failure and reports whether the source is now locked.
func (l *Limiter) Fail(source string) (time.Time, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock.Now()
	l.pruneLocked(now)
	e, ok := l.entries[source]
	if !ok || now.Sub(e.first) > l.window || (!e.lockedUntil.IsZero() && !now.Before(e.lockedUntil)) {
		e = &limitEntry{first: now}
		l.entries[source] = e
	}
	e.fails++
	if e.fails >= l.threshold {
		e.lockedUntil = now.Add(l.lockFor)
		return e.lockedUntil, true
	}
	return time.Time{}, false
}

// Reset forgets the failures of source (after a successful login).
func (l *Limiter) Reset(source string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, source)
}

func (l *Limiter) pruneLocked(now time.Time) {
	if len(l.entries) < 10000 {
		return
	}
	for k, e := range l.entries {
		if now.Sub(e.first) > l.window && !now.Before(e.lockedUntil) {
			delete(l.entries, k)
		}
	}
}
