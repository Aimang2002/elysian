// Package stats samples resource usage of running units into per-unit
// in-memory ring buffers (overview section 10). It is not a metrics store:
// samples are lost on manager restart.
package stats

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/registry"
)

// Options configures the sampler.
type Options struct {
	Units     *registry.Units
	Providers *core.Registry[core.Provider]
	Clock     core.Clock
	Logger    *slog.Logger
	// Interval between samples (default 10s); Keep samples per unit
	// (default 360, one hour at the default interval).
	Interval time.Duration
	Keep     int
}

// Sampler collects samples.
type Sampler struct {
	opts Options
	mu   sync.Mutex
	ring map[core.UnitID]*ring
}

type ring struct {
	buf   []core.Stats
	start int
	n     int
}

func (r *ring) add(s core.Stats) {
	if r.n < len(r.buf) {
		r.buf[(r.start+r.n)%len(r.buf)] = s
		r.n++
		return
	}
	r.buf[r.start] = s
	r.start = (r.start + 1) % len(r.buf)
}

func (r *ring) all() []core.Stats {
	out := make([]core.Stats, 0, r.n)
	for i := 0; i < r.n; i++ {
		out = append(out, r.buf[(r.start+i)%len(r.buf)])
	}
	return out
}

// New creates a sampler.
func New(opts Options) *Sampler {
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.Interval <= 0 {
		opts.Interval = 10 * time.Second
	}
	if opts.Keep <= 0 {
		opts.Keep = 360
	}
	return &Sampler{opts: opts, ring: map[core.UnitID]*ring{}}
}

// Interval returns the sampling interval.
func (s *Sampler) Interval() time.Duration { return s.opts.Interval }

// Run samples until ctx is done.
func (s *Sampler) Run(ctx context.Context) {
	t := s.opts.Clock.NewTicker(s.opts.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
			s.SampleOnce(ctx)
		}
	}
}

// SampleOnce takes one sample of every running unit whose provider can
// report stats, and drops buffers of units that no longer exist.
func (s *Sampler) SampleOnce(ctx context.Context) {
	present := map[core.UnitID]bool{}
	for _, v := range s.opts.Units.List() {
		present[v.ID] = true
		if v.Status.Phase != core.PhaseRunning {
			continue
		}
		p, ok := s.opts.Providers.Get(v.Unit.Spec.Provider)
		if !ok {
			continue
		}
		st, ok := p.(core.Statser)
		if !ok {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		sample, err := st.Stats(cctx, v.Ref())
		cancel()
		if err != nil {
			s.opts.Logger.Debug("stats sample failed", "unit", v.ID, "err", err)
			continue
		}
		s.mu.Lock()
		r, ok := s.ring[v.ID]
		if !ok {
			r = &ring{buf: make([]core.Stats, s.opts.Keep)}
			s.ring[v.ID] = r
		}
		r.add(sample)
		s.mu.Unlock()
	}
	s.mu.Lock()
	for id := range s.ring {
		if !present[id] {
			delete(s.ring, id)
		}
	}
	s.mu.Unlock()
}

// Samples returns the samples of a unit, oldest first.
func (s *Sampler) Samples(id core.UnitID) []core.Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.ring[id]
	if !ok {
		return []core.Stats{}
	}
	return r.all()
}

// Sparkline geometry: the last hour in 24 buckets of 150 seconds.
const (
	SparklinePoints = 24
	SparklineWindow = time.Hour
	// SparklineWindowName is SparklineWindow as the API spells it.
	SparklineWindowName = "1h"
	sparklineBucket     = SparklineWindow / SparklinePoints
)

// Sparklines returns, for every unit with at least one sample in the last
// SparklineWindow, SparklinePoints averages of cpu_percent, oldest first.
// See SparklinesAt.
func (s *Sampler) Sparklines() map[core.UnitID][]*float64 {
	return s.SparklinesAt(s.opts.Clock.Now())
}

// SparklinesAt is Sparklines for a given "now". The window [now-1h, now] is
// cut into equal buckets; a bucket's value is the mean cpu_percent of the
// samples whose time falls into it and nil when none does. Samples outside
// the window are ignored, and a unit left without any sample in the window
// is omitted.
func (s *Sampler) SparklinesAt(now time.Time) map[core.UnitID][]*float64 {
	from := now.Add(-SparklineWindow)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[core.UnitID][]*float64, len(s.ring))
	for id, r := range s.ring {
		var sum [SparklinePoints]float64
		var n [SparklinePoints]int
		seen := false
		for i := 0; i < r.n; i++ {
			smp := r.buf[(r.start+i)%len(r.buf)]
			if smp.Time.Before(from) || smp.Time.After(now) {
				continue
			}
			b := int(smp.Time.Sub(from) / sparklineBucket)
			if b >= SparklinePoints { // exactly now
				b = SparklinePoints - 1
			}
			sum[b] += smp.CPUPercent
			n[b]++
			seen = true
		}
		if !seen {
			continue
		}
		vals := make([]*float64, SparklinePoints)
		for b := range vals {
			if n[b] > 0 {
				v := sum[b] / float64(n[b])
				vals[b] = &v
			}
		}
		out[id] = vals
	}
	return out
}
