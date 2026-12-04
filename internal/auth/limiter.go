package auth

import (
	"sync"
	"time"

	"github.com/Aimang2002/hearth/internal/core"
)

// Limiter counts failed logins per source address. After Threshold
// failures within Window the source is locked for LockFor. Attempts while
// a source is locked are only counted (Suppress); TakeSummaries hands the
// counts out once the lock is over (SPEC-0012 3.2).
type Limiter struct {
	clock     core.Clock
	threshold int
	window    time.Duration
	lockFor   time.Duration

	mu      sync.Mutex
	entries map[string]*limitEntry
	// done are the summaries of locks that ended (or whose source logged
	// in) and that nobody took yet.
	done []LockSummary
}

type limitEntry struct {
	fails       int
	first       time.Time
	lockedUntil time.Time
	// suppressed counts the attempts during the lock; name is the last
	// one's username as LogName writes it.
	suppressed int
	name       string
}

// LockSummary is what a locked source tried while it was locked: the
// number of attempts that were not recorded one by one, and the last
// username (as LogName writes it).
type LockSummary struct {
	Source      string
	Suppressed  int
	Username    string
	LockedUntil time.Time
}

// maxSummaries bounds the summaries kept between two TakeSummaries; the
// oldest are dropped beyond it.
const maxSummaries = 10000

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

// Suppress counts an attempt of a locked source instead of recording it;
// name is the attempt's username as LogName writes it. It reports false
// when the source is not locked (nothing is counted).
func (l *Limiter) Suppress(source, name string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[source]
	if !ok || !l.clock.Now().Before(e.lockedUntil) {
		return false
	}
	e.suppressed++
	e.name = name
	return true
}

// Fail records a failure and reports whether the source is now locked.
func (l *Limiter) Fail(source string) (time.Time, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock.Now()
	l.pruneLocked(now)
	e, ok := l.entries[source]
	if !ok || now.Sub(e.first) > l.window || (!e.lockedUntil.IsZero() && !now.Before(e.lockedUntil)) {
		if ok {
			l.retire(source, e)
		}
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

// Reset forgets the failures of source (after a successful login); the
// attempts counted during its lock are kept for TakeSummaries.
func (l *Limiter) Reset(source string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e, ok := l.entries[source]; ok {
		l.retire(source, e)
	}
	delete(l.entries, source)
}

// TakeSummaries returns the summaries of the locks that are over (ended,
// or their source logged in) and forgets them.
func (l *Limiter) TakeSummaries() []LockSummary {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock.Now()
	for src, e := range l.entries {
		if e.suppressed > 0 && !now.Before(e.lockedUntil) {
			l.retire(src, e)
		}
	}
	out := l.done
	l.done = nil
	return out
}

// retire moves the attempts counted for e into a summary. Callers hold mu.
func (l *Limiter) retire(source string, e *limitEntry) {
	if e.suppressed == 0 {
		return
	}
	if len(l.done) >= maxSummaries {
		l.done = l.done[1:]
	}
	l.done = append(l.done, LockSummary{Source: source, Suppressed: e.suppressed, Username: e.name, LockedUntil: e.lockedUntil})
	e.suppressed, e.name = 0, ""
}

func (l *Limiter) pruneLocked(now time.Time) {
	if len(l.entries) < 10000 {
		return
	}
	for k, e := range l.entries {
		if now.Sub(e.first) > l.window && !now.Before(e.lockedUntil) {
			l.retire(k, e)
			delete(l.entries, k)
		}
	}
}
