package probe

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// HealthSink receives health transitions. The unit table implements it.
type HealthSink interface {
	SetHealth(id core.UnitID, h core.Health, message string)
}

// StateFunc reports the current phase of a unit and an identity of its
// running instance (for example pid and start time). Probes only run while
// the unit is running; when the instance identity changes (the unit was
// restarted) the failure count and health start over.
type StateFunc func(id core.UnitID) InstanceState

// InstanceState is what the scheduler needs to know about a unit's
// current instance.
type InstanceState struct {
	Phase core.Phase
	// Instance identifies the running instance (pid and start time).
	Instance string
	// StartedAt is when the instance started; the health check's
	// start_period counts from here (zero: from when it was first seen).
	StartedAt time.Time
}

// Scheduler runs one check loop per unit with a health spec. Checks start
// at a random offset and each interval is jittered by ±10% so that checks
// do not fire together; a unit becomes unhealthy only after the configured
// number of consecutive failures, and healthy after one success.
type Scheduler struct {
	probes *Registry
	sink   HealthSink
	state  StateFunc
	log    *slog.Logger
	clock  core.Clock

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu     sync.Mutex
	checks map[core.UnitID]*check
}

type check struct {
	cancel context.CancelFunc
	done   chan struct{}
	spec   core.HealthSpec
}

// NewScheduler creates a scheduler; Close stops all checks.
func NewScheduler(probes *Registry, sink HealthSink, state StateFunc, clock core.Clock, log *slog.Logger) *Scheduler {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if clock == nil {
		clock = core.SystemClock{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Scheduler{probes: probes, sink: sink, state: state, clock: clock, log: log, ctx: ctx, cancel: cancel, checks: map[core.UnitID]*check{}}
}

// Supervise runs the checks under l (SPEC-0013 A6): a check that panics
// is logged and runs again after a pause. Call it before the first Set.
func (s *Scheduler) Supervise(l *core.Loops) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ctx = core.WithLoops(s.ctx, l)
}

// Set starts, replaces or (h == nil) removes the check of a unit.
func (s *Scheduler) Set(id core.UnitID, h *core.HealthSpec) {
	s.mu.Lock()
	old := s.checks[id]
	if old != nil && h != nil && equalSpec(old.spec, *h) {
		s.mu.Unlock()
		return
	}
	delete(s.checks, id)
	var c *check
	if h != nil && s.ctx.Err() == nil {
		f, err := s.probes.Lookup(h.Type)
		var p core.Probe
		if err == nil {
			p, err = f.New(*h)
		}
		if err != nil {
			s.log.Error("cannot create probe", "unit", id, "err", err)
		} else {
			ctx, cancel := context.WithCancel(s.ctx)
			c = &check{cancel: cancel, done: make(chan struct{}), spec: *h}
			s.checks[id] = c
			s.wg.Add(1)
			spec := *h
			go func() {
				defer s.wg.Done()
				defer close(c.done)
				core.RunLoop(ctx, "health", func(ctx context.Context) { s.loop(ctx, id, spec, p) })
			}()
		}
	}
	s.mu.Unlock()
	if old != nil {
		old.cancel()
		<-old.done
	}
}

func equalSpec(a, b core.HealthSpec) bool {
	return a.Type == b.Type && a.Interval == b.Interval && a.Timeout == b.Timeout && a.Failures == b.Failures &&
		a.OnUnhealthy == b.OnUnhealthy && sameConfig(a.Config, b.Config)
}

func sameConfig(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || !deepEqual(v, bv) {
			return false
		}
	}
	return true
}

func (s *Scheduler) loop(ctx context.Context, id core.UnitID, h core.HealthSpec, p core.Probe) {
	interval := h.EffectiveInterval()
	threshold := h.EffectiveFailures()
	first := interval
	if first > time.Second {
		first = time.Second
	}
	wait := time.Duration(rand.Int64N(int64(first) + 1))
	health := core.HealthUnknown
	failures := 0
	instance := ""
	// Inside start_period after an instance starts, failures do not count
	// and health shows "starting"; the first success ends the grace.
	var graceUntil time.Time
	set := func(next core.Health, msg string) {
		if next != health {
			health = next
			s.sink.SetHealth(id, next, msg)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		jitter := time.Duration(rand.Int64N(int64(interval)/5+1)) - interval/10
		wait = interval + jitter
		st := s.state(id)
		if st.Phase != core.PhaseRunning {
			failures, instance, graceUntil = 0, "", time.Time{}
			set(core.HealthUnknown, "")
			continue
		}
		if st.Instance != instance {
			failures, instance = 0, st.Instance
			started := st.StartedAt
			if started.IsZero() {
				started = s.clock.Now()
			}
			graceUntil = started.Add(h.StartPeriod.D())
			set(core.HealthUnknown, "")
		}
		cctx, cancel := context.WithTimeout(ctx, h.EffectiveTimeout())
		res := p.Check(cctx)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if res.OK {
			failures = 0
			graceUntil = time.Time{}
			set(core.HealthHealthy, "")
			continue
		}
		if s.clock.Now().Before(graceUntil) {
			set(core.HealthStarting, res.Message)
			continue
		}
		failures++
		if failures >= threshold {
			set(core.HealthUnhealthy, res.Message)
		}
	}
}

// Close stops every check and waits for the loops to exit.
func (s *Scheduler) Close() {
	s.cancel()
	s.wg.Wait()
}
