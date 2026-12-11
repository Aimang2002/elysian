package auth

import (
	"runtime"
	"sync"
	"time"

	"github.com/Aimang2002/elysian/internal/bounded"
	"github.com/Aimang2002/elysian/internal/core"
)

// LoginLimits bound the password checks (argon2id) the panel does for
// logins and password changes (SPEC-0013 A1). Zero fields take the
// defaults.
type LoginLimits struct {
	// Rate and Burst: checks per second and burst for one source address
	// (default 2 and 10).
	Rate  float64
	Burst int
	// GlobalRate: checks per second for all sources together (default
	// 10). Sources that logged in successfully before are not counted
	// against it, so a flood from many addresses cannot keep the owner
	// out.
	GlobalRate float64
	// Concurrency: checks running at the same time (default half the CPU
	// cores, at least 1).
	Concurrency int
}

// DefaultLoginConcurrency is half the CPU cores, at least 1.
func DefaultLoginConcurrency() int { return max(1, runtime.NumCPU()/2) }

func (l LoginLimits) withDefaults() LoginLimits {
	if l.Rate <= 0 {
		l.Rate = 2
	}
	if l.Burst <= 0 {
		l.Burst = 10
	}
	if l.GlobalRate <= 0 {
		l.GlobalRate = 10
	}
	if l.Concurrency <= 0 {
		l.Concurrency = DefaultLoginConcurrency()
	}
	return l
}

// Bounds of the gate's tables: per-source buckets and the sources that
// logged in successfully (SPEC-0013 A4). Beyond them the least recently
// used entry is dropped: a dropped bucket starts full again (at most one
// more burst for an address that was idle the longest), a dropped known
// source counts against the global rate again.
const (
	maxSourceBuckets = 10000
	maxKnownSources  = 1024
)

// loginGate admits password checks: a token bucket per source, a global
// bucket and a semaphore on the checks in progress. A refused check is not
// queued: the caller answers 429 at once.
type loginGate struct {
	clock core.Clock
	lim   LoginLimits
	sem   chan struct{}

	mu      sync.Mutex
	sources *bounded.Map[string, *tokenBucket]
	global  tokenBucket
	known   *bounded.Map[string, time.Time]
	refused int
}

type tokenBucket struct {
	tokens float64
	last   time.Time
}

// take refills b at rate up to burst and takes one token if there is one.
func (b *tokenBucket) take(now time.Time, rate float64, burst int) bool {
	if b.last.IsZero() {
		b.tokens, b.last = float64(burst), now
	}
	b.tokens = min(float64(burst), b.tokens+now.Sub(b.last).Seconds()*rate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func newLoginGate(clock core.Clock, lim LoginLimits) *loginGate {
	lim = lim.withDefaults()
	return &loginGate{clock: clock, lim: lim, sem: make(chan struct{}, lim.Concurrency),
		sources: bounded.New[string, *tokenBucket](maxSourceBuckets), known: bounded.New[string, time.Time](maxKnownSources)}
}

// enter admits one password check from source. It returns the function
// that ends the check, or a rate_limited error.
func (g *loginGate) enter(source string) (func(), error) {
	g.mu.Lock()
	now := g.clock.Now()
	b, ok := g.sources.Get(source)
	if ok {
		g.sources.Touch(source)
	} else {
		b = &tokenBucket{}
		g.sources.Put(source, b)
	}
	if !b.take(now, g.lim.Rate, g.lim.Burst) {
		g.refused++
		wait := (1 - b.tokens) / g.lim.Rate
		g.mu.Unlock()
		return nil, limitedError("too many login attempts from this address", wait)
	}
	if _, known := g.known.Get(source); !known && !g.global.take(now, g.lim.GlobalRate, max(1, int(g.lim.GlobalRate))) {
		g.refused++
		g.mu.Unlock()
		return nil, limitedError("too many login attempts on this panel right now", 1)
	}
	g.mu.Unlock()
	select {
	case g.sem <- struct{}{}:
		return func() { <-g.sem }, nil
	default:
		g.mu.Lock()
		g.refused++
		g.mu.Unlock()
		return nil, limitedError("too many password checks in progress", 1)
	}
}

// succeeded remembers source as one that logged in successfully: its
// checks are no longer counted against the global rate.
func (g *loginGate) succeeded(source string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.known.Put(source, g.clock.Now())
}

// isKnown reports whether source logged in successfully before (and is
// still on the bounded list).
func (g *loginGate) isKnown(source string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, ok := g.known.Get(source)
	return ok
}

// takeRefused returns the number of checks refused since the last call.
func (g *loginGate) takeRefused() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := g.refused
	g.refused = 0
	return n
}

func (g *loginGate) size() (sources, known int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.sources.Len(), g.known.Len()
}

// takeEvicted returns how many entries each table's bound dropped since
// the last call.
func (g *loginGate) takeEvicted() (sources, known int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.sources.TakeEvicted(), g.known.TakeEvicted()
}

func limitedError(msg string, waitSeconds float64) *core.Error {
	secs := int(waitSeconds) + 1
	return core.NewError(core.CodeRateLimited, msg).WithHint("wait a moment before trying again").
		WithDetail("retry_after_seconds", secs)
}
