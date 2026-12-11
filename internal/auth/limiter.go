package auth

import (
	"sync"
	"time"

	"github.com/Aimang2002/elysian/internal/bounded"
	"github.com/Aimang2002/elysian/internal/core"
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

	mu sync.Mutex
	// entries are bounded (maxLimitEntries, SPEC-0013 A4): beyond it the
	// least recently used source is forgotten (its attempts counted
	// during a lock go to the summaries first).
	entries *bounded.Map[string, *limitEntry]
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
// oldest are dropped beyond it. maxLimitEntries bounds the sources with
// failures on record.
const (
	maxSummaries    = 10000
	maxLimitEntries = 10000
)

// NewLimiter creates a limiter (threshold 5, lock 5 minutes per the spec).
func NewLimiter(clock core.Clock, threshold int, window, lockFor time.Duration) *Limiter {
	return &Limiter{clock: clock, threshold: threshold, window: window, lockFor: lockFor, entries: bounded.New[string, *limitEntry](maxLimitEntries)}
}

// Locked reports whether source is locked and until when.
func (l *Limiter) Locked(source string) (time.Time, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries.Get(source)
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
	e, ok := l.entries.Get(source)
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
	e, ok := l.entries.Get(source)
	if !ok || now.Sub(e.first) > l.window || (!e.lockedUntil.IsZero() && !now.Before(e.lockedUntil)) {
		if ok {
			l.retire(source, e)
		}
		e = &limitEntry{first: now}
	}
	if k, old, dropped := l.entries.Put(source, e); dropped {
		l.retire(k, old)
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
	if e, ok := l.entries.Get(source); ok {
		l.retire(source, e)
	}
	l.entries.Delete(source)
}

// TakeSummaries returns the summaries of the locks that are over (ended,
// or their source logged in) and forgets them.
func (l *Limiter) TakeSummaries() []LockSummary {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock.Now()
	l.entries.Range(func(src string, e *limitEntry) bool {
		if e.suppressed > 0 && !now.Before(e.lockedUntil) {
			l.retire(src, e)
		}
		return true
	})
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

// size is the number of sources on record.
func (l *Limiter) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.entries.Len()
}

// takeEvicted returns how many sources the bound dropped since the last
// call.
func (l *Limiter) takeEvicted() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.entries.TakeEvicted()
}
