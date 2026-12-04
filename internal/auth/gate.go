package auth

import (
	"runtime"
	"sync"
	"time"

	"github.com/Aimang2002/hearth/internal/core"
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
// logged in successfully.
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
	sources map[string]*tokenBucket
	global  tokenBucket
	known   map[string]time.Time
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
		sources: map[string]*tokenBucket{}, known: map[string]time.Time{}}
}

// enter admits one password check from source. It returns the function
// that ends the check, or a rate_limited error.
func (g *loginGate) enter(source string) (func(), error) {
	g.mu.Lock()
	now := g.clock.Now()
	b, ok := g.sources[source]
	if !ok {
		g.makeRoom(now)
		b = &tokenBucket{}
		g.sources[source] = b
	}
	if !b.take(now, g.lim.Rate, g.lim.Burst) {
		g.refused++
		wait := (1 - b.tokens) / g.lim.Rate
		g.mu.Unlock()
		return nil, limitedError("too many login attempts from this address", wait)
	}
	if _, known := g.known[source]; !known && !g.global.take(now, g.lim.GlobalRate, max(1, int(g.lim.GlobalRate))) {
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

// makeRoom keeps the per-source table under its bound: buckets that have
// refilled completely carry no state and go first; then any. Callers hold
// mu.
func (g *loginGate) makeRoom(now time.Time) {
	if len(g.sources) < maxSourceBuckets {
		return
	}
	full := time.Duration(float64(g.lim.Burst) / g.lim.Rate * float64(time.Second))
	for k, b := range g.sources {
		if now.Sub(b.last) >= full {
			delete(g.sources, k)
		}
	}
	for k := range g.sources {
		if len(g.sources) < maxSourceBuckets {
			break
		}
		delete(g.sources, k)
	}
}

// succeeded remembers source as one that logged in successfully: its
// checks are no longer counted against the global rate.
func (g *loginGate) succeeded(source string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.clock.Now()
	if _, ok := g.known[source]; !ok && len(g.known) >= maxKnownSources {
		oldest, at := "", now
		for k, t := range g.known {
			if !t.After(at) {
				oldest, at = k, t
			}
		}
		delete(g.known, oldest)
	}
	g.known[source] = now
}

// isKnown reports whether source logged in successfully before (and is
// still on the bounded list).
func (g *loginGate) isKnown(source string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, ok := g.known[source]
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
	return len(g.sources), len(g.known)
}

func limitedError(msg string, waitSeconds float64) *core.Error {
	secs := int(waitSeconds) + 1
	return core.NewError(core.CodeRateLimited, msg).WithHint("wait a moment before trying again").
		WithDetail("retry_after_seconds", secs)
}
