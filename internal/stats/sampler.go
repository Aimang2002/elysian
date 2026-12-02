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
	// MinuteKeep points of the one-minute buffer per unit (default 1440,
	// 24 hours).
	MinuteKeep int
}

// Sampler collects samples.
type Sampler struct {
	opts Options
	mu   sync.Mutex
	ring map[core.UnitID]*series
}

// ring is a fixed-size buffer of samples, oldest first.
type ring struct {
	buf   []core.Stats
	start int
	n     int
}

func newRing(size int) *ring { return &ring{buf: make([]core.Stats, size)} }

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

// minuteAcc builds the current minute's point from the fine samples that
// fall into it.
type minuteAcc struct {
	minute time.Time // start of the minute; zero while empty
	sumCPU float64
	n      int
	maxRSS uint64
	last   core.Stats
}

// series is everything kept for one unit: the fine ring (one hour at the
// default interval), the one-minute ring (24 hours) and the minute being
// built. A minute is written to the ring when it is over; a minute without
// samples is never written, so clients see a gap.
type series struct {
	fine   *ring
	minute *ring
	acc    minuteAcc
}

func (u *series) add(s core.Stats) {
	u.fine.add(s)
	m := s.Time.Truncate(time.Minute)
	if u.acc.n > 0 && !m.Equal(u.acc.minute) {
		u.flush()
	}
	if u.acc.n == 0 {
		u.acc.minute = m
	}
	u.acc.sumCPU += s.CPUPercent
	u.acc.n++
	u.acc.maxRSS = max(u.acc.maxRSS, s.RSSBytes)
	u.acc.last = s
}

// flush writes the minute being built (if any) as one point: mean CPU,
// maximum RSS, last cumulative CPU seconds and process count.
func (u *series) flush() {
	a := u.acc
	if a.n == 0 {
		return
	}
	u.minute.add(core.Stats{
		Time:       a.minute,
		CPUSeconds: a.last.CPUSeconds,
		CPUPercent: a.sumCPU / float64(a.n),
		RSSBytes:   a.maxRSS,
		Processes:  a.last.Processes,
	})
	u.acc = minuteAcc{}
}

// closeMinutes writes the minute being built when it is over at now.
func (u *series) closeMinutes(now time.Time) {
	if u.acc.n > 0 && u.acc.minute.Before(now.Truncate(time.Minute)) {
		u.flush()
	}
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
	if opts.MinuteKeep <= 0 {
		opts.MinuteKeep = 1440
	}
	return &Sampler{opts: opts, ring: map[core.UnitID]*series{}}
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
			r = &series{fine: newRing(s.opts.Keep), minute: newRing(s.opts.MinuteKeep)}
			s.ring[v.ID] = r
		}
		r.add(sample)
		s.mu.Unlock()
	}
	now := s.opts.Clock.Now()
	s.mu.Lock()
	for id, u := range s.ring {
		if !present[id] {
			delete(s.ring, id)
			continue
		}
		u.closeMinutes(now)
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
	return r.fine.all()
}

// Latest returns every unit's newest sample that is not older than maxAge.
func (s *Sampler) Latest(maxAge time.Duration) map[core.UnitID]core.Stats {
	from := s.opts.Clock.Now().Add(-maxAge)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[core.UnitID]core.Stats, len(s.ring))
	for id, u := range s.ring {
		if u.fine.n == 0 {
			continue
		}
		last := u.fine.buf[(u.fine.start+u.fine.n-1)%len(u.fine.buf)]
		if !last.Time.Before(from) {
			out[id] = last
		}
	}
	return out
}

// Range is how far back a series query looks.
type Range string

// The ranges of GET /units/{id}/stats.
const (
	Range15m Range = "15m"
	Range1h  Range = "1h"
	Range6h  Range = "6h"
	Range24h Range = "24h"
)

// ParseRange validates a range parameter; "" is the default, one hour.
func ParseRange(v string) (Range, bool) {
	switch Range(v) {
	case "":
		return Range1h, true
	case Range15m, Range1h, Range6h, Range24h:
		return Range(v), true
	}
	return "", false
}

func (r Range) window() time.Duration {
	switch r {
	case Range15m:
		return 15 * time.Minute
	case Range6h:
		return 6 * time.Hour
	case Range24h:
		return 24 * time.Hour
	}
	return time.Hour
}

// Series returns a unit's samples for a range, oldest first, and the
// granularity they have (the sampling interval, or one minute).
//
// 15m and 1h read the fine buffer, 6h and 24h the one-minute buffer. With
// all set (no range given) the whole fine buffer is returned, exactly what
// Samples returns. Minute points are written when the minute is over.
func (s *Sampler) Series(id core.UnitID, r Range, all bool) ([]core.Stats, time.Duration) {
	now := s.opts.Clock.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.ring[id]
	if !ok {
		if r == Range6h || r == Range24h {
			return []core.Stats{}, time.Minute
		}
		return []core.Stats{}, s.opts.Interval
	}
	u.closeMinutes(now)
	src, step := u.fine, s.opts.Interval
	if r == Range6h || r == Range24h {
		src, step = u.minute, time.Minute
	}
	pts := src.all()
	if all {
		return pts, step
	}
	from := now.Add(-r.window())
	out := make([]core.Stats, 0, len(pts))
	for _, p := range pts {
		if !p.Time.Before(from) {
			out = append(out, p)
		}
	}
	return out, step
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
		fine := r.fine
		for i := 0; i < fine.n; i++ {
			smp := fine.buf[(fine.start+i)%len(fine.buf)]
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
