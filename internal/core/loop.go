package core

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"
)

// Loops supervises the panel's long-running background loops (SPEC-0013
// A6): reconcile, sampling, alerting, notification sending, retention,
// sweeps and watchers. A loop that panics is not allowed to take the
// panel down: the panic is recovered, logged with its stack, and the loop
// runs again after a backoff.
//
// The supervisor travels in the context (WithLoops), so that loops
// started deep inside a package by another loop are supervised the same
// way without extra wiring. Without one in the context RunLoop still
// recovers, with the default backoff and slog.Default.
type Loops struct {
	// Logger receives one error line per recovered panic.
	Logger *slog.Logger
	// Clock times the backoff (default SystemClock).
	Clock Clock
	// MinBackoff and MaxBackoff bound the wait before a loop runs again
	// (defaults 1s and 1m). The wait doubles after each panic and starts
	// over once a run lasted MaxBackoff without panicking.
	MinBackoff, MaxBackoff time.Duration
	// Fault, when set, is called at the start of every run of every loop,
	// inside the recovered region: tests make it panic to prove that each
	// loop survives a panic and runs again (fault injection). Production
	// code never sets it.
	Fault func(name string, run int)

	mu     sync.Mutex
	runs   map[string]int
	panics map[string]int
}

type loopsKey struct{}

// WithLoops returns ctx carrying the supervisor l.
func WithLoops(ctx context.Context, l *Loops) context.Context {
	return context.WithValue(ctx, loopsKey{}, l)
}

func loopsFrom(ctx context.Context) *Loops { return LoopsFrom(ctx, nil) }

// LoopsFrom returns the supervisor in ctx, or a default one that logs to
// fallback (nil: slog.Default). Work that outlives ctx but should stay
// under its supervisor carries it over with WithLoops.
func LoopsFrom(ctx context.Context, fallback *slog.Logger) *Loops {
	if l, ok := ctx.Value(loopsKey{}).(*Loops); ok && l != nil {
		return l
	}
	return &Loops{Logger: fallback}
}

// LoopStats is how often a loop ran and how often it panicked.
type LoopStats struct {
	Runs   int
	Panics int
}

// Stats returns the counters of the loop called name.
func (l *Loops) Stats(name string) LoopStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return LoopStats{Runs: l.runs[name], Panics: l.panics[name]}
}

// Names lists the loops that ran at least once.
func (l *Loops) Names() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, 0, len(l.runs))
	for n := range l.runs {
		out = append(out, n)
	}
	return out
}

func (l *Loops) count(name string, panicked bool) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.runs == nil {
		l.runs, l.panics = map[string]int{}, map[string]int{}
	}
	if panicked {
		l.panics[name]++
		return l.panics[name]
	}
	l.runs[name]++
	return l.runs[name]
}

func (l *Loops) logger() *slog.Logger {
	if l.Logger != nil {
		return l.Logger
	}
	return slog.Default()
}

func (l *Loops) clock() Clock {
	if l.Clock != nil {
		return l.Clock
	}
	return SystemClock{}
}

func (l *Loops) backoffs() (time.Duration, time.Duration) {
	lo, hi := l.MinBackoff, l.MaxBackoff
	if lo <= 0 {
		lo = time.Second
	}
	if hi < lo {
		hi = max(lo, time.Minute)
	}
	return lo, hi
}

// RunLoop runs fn(ctx) until it returns or ctx is done. When fn panics,
// the panic is recovered and logged (loop name, value, stack), and fn
// runs again after the backoff; the panel goes on. fn must therefore be
// safe to run again: whatever it starts it must stop on its way out
// (cancel and wait in defers), and what it closes on a normal return it
// must not close while unwinding a panic. RunLoop blocks; run it in a
// goroutine the caller waits for.
func RunLoop(ctx context.Context, name string, fn func(ctx context.Context)) {
	l := loopsFrom(ctx)
	lo, hi := l.backoffs()
	wait := lo
	for {
		start := l.clock().Now()
		v, stack, panicked := runOnce(ctx, l, name, fn)
		if !panicked {
			return
		}
		n := l.count(name, true)
		if l.clock().Now().Sub(start) >= hi {
			wait = lo
		}
		l.logger().Error("background loop panicked; it runs again after a pause", "loop", name, "panic", fmt.Sprint(v),
			"panics", n, "restart_in", wait.String(), "stack", stack)
		if ctx.Err() != nil {
			return
		}
		done := make(chan struct{})
		t := l.clock().AfterFunc(wait, func() { close(done) })
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-done:
		}
		wait = min(2*wait, hi)
	}
}

func runOnce(ctx context.Context, l *Loops, name string, fn func(ctx context.Context)) (v any, stack string, panicked bool) {
	defer func() {
		if r := recover(); r != nil {
			v, stack, panicked = r, string(debug.Stack()), true
		}
	}()
	run := l.count(name, false)
	if l.Fault != nil {
		l.Fault(name, run)
	}
	fn(ctx)
	return nil, "", false
}

// GoLoop starts RunLoop(ctx, name, fn) in a goroutine and counts it in wg
// (nil: not counted).
func GoLoop(ctx context.Context, wg *sync.WaitGroup, name string, fn func(ctx context.Context)) {
	if wg != nil {
		wg.Add(1)
	}
	go func() {
		if wg != nil {
			defer wg.Done()
		}
		RunLoop(ctx, name, fn)
	}()
}

// Guard runs fn(ctx) once and recovers a panic in it: the panic is logged
// like RunLoop's and Guard returns true; fn is not run again. It is for
// one-shot work in its own goroutine (sending one notification) where a
// panic must cost only that piece of work.
func Guard(ctx context.Context, name string, fn func(ctx context.Context)) (panicked bool) {
	l := loopsFrom(ctx)
	v, stack, panicked := runOnce(ctx, l, name, fn)
	if panicked {
		n := l.count(name, true)
		l.logger().Error("background task panicked; it was abandoned", "task", name, "panic", fmt.Sprint(v), "panics", n, "stack", stack)
	}
	return panicked
}
