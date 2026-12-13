// Package stats samples resource usage of running units into per-unit
// in-memory ring buffers (overview section 10). Every finished minute is
// also written to the store and kept retention.metrics; at start-up the
// buffers are filled again from it, so a restart loses at most the minute
// in progress (SPEC-0019).
package stats

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/registry"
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
	// Store keeps the finished minutes (nil: memory only); Retention is
	// how long [30d]; below Storage's low mark nothing is written.
	Store     core.UnitMetricsStore
	Retention time.Duration
	Storage   core.StorageGuard
}

// Sampler collects samples.
type Sampler struct {
	opts Options
	mu   sync.Mutex
	ring map[core.UnitID]*series
	// pending are the minutes finished since the last write to the store.
	pending   []core.UnitMinute
	lastPrune time.Time
	restore   sync.Once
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
	maxCPU float64
	sumRSS float64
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
	// seed are the stored minutes of the hour before the first fine
	// sample, read at start-up; the 15m and 1h ranges and the sparklines
	// show them, Latest never does.
	seed []core.Stats
	// done collects the minutes this unit finished (written to the store).
	done func(core.UnitMinute)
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
	u.acc.maxCPU = max(u.acc.maxCPU, s.CPUPercent)
	u.acc.sumRSS += float64(s.RSSBytes)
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
	if u.done != nil {
		u.done(core.UnitMinute{Minute: a.minute, CPU: a.sumCPU / float64(a.n), CPUMax: a.maxCPU,
			RSS: uint64(a.sumRSS / float64(a.n)), RSSMax: a.maxRSS, CPUSeconds: a.last.CPUSeconds, Processes: a.last.Processes})
	}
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
	if opts.Retention <= 0 {
		opts.Retention = 30 * 24 * time.Hour
	}
	return &Sampler{opts: opts, ring: map[core.UnitID]*series{}}
}

// newSeries creates a unit's buffers; its finished minutes go to pending
// (s.mu held).
func (s *Sampler) newSeries(id core.UnitID) *series {
	u := &series{fine: newRing(s.opts.Keep), minute: newRing(s.opts.MinuteKeep)}
	if s.opts.Store != nil {
		name := id.String()
		u.done = func(m core.UnitMinute) {
			m.Unit = name
			s.pending = append(s.pending, m)
		}
	}
	return u
}

// Restore fills the buffers from the store before the first sample: the
// minute buffer with the last MinuteKeep minutes, and the hour before now
// as each unit's seed (SPEC-0019 3.3).
func (s *Sampler) Restore(ctx context.Context) {
	if s.opts.Store == nil {
		return
	}
	now := s.opts.Clock.Now()
	rows, err := s.opts.Store.AllUnitMinutes(ctx, now.Add(-time.Duration(s.opts.MinuteKeep)*time.Minute), now)
	if err != nil {
		s.opts.Logger.Warn("read unit minutes", "err", err)
		return
	}
	hour := now.Add(-time.Hour)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range rows {
		id, err := core.ParseUnitID(m.Unit)
		if err != nil {
			continue
		}
		u, ok := s.ring[id]
		if !ok {
			u = s.newSeries(id)
			s.ring[id] = u
		}
		st := minuteStats(m)
		u.minute.add(st)
		if !m.Minute.Before(hour) {
			u.seed = append(u.seed, st)
		}
	}
}

// minuteStats is a stored minute as a point: mean CPU and maximum memory,
// like the minute buffer.
func minuteStats(m core.UnitMinute) core.Stats {
	return core.Stats{Time: m.Minute, CPUSeconds: m.CPUSeconds, CPUPercent: m.CPU, RSSBytes: m.RSSMax, Processes: m.Processes}
}

// persist writes the finished minutes and, every hour, deletes the old
// ones.
func (s *Sampler) persist(ctx context.Context, now time.Time) {
	if s.opts.Store == nil {
		return
	}
	s.mu.Lock()
	rows := s.pending
	s.pending = nil
	prune := now.Sub(s.lastPrune) >= time.Hour
	if prune {
		s.lastPrune = now
	}
	s.mu.Unlock()
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if len(rows) > 0 && core.StorageLevelOf(s.opts.Storage) < core.StorageLow {
		if err := s.opts.Store.SaveUnitMinutes(wctx, rows); err != nil {
			s.opts.Logger.Warn("save unit minutes", "err", err)
		}
	}
	if prune {
		if _, err := s.opts.Store.PruneUnitMinutes(wctx, now.Add(-s.opts.Retention)); err != nil {
			s.opts.Logger.Warn("prune unit minutes", "err", err)
		}
	}
}

// flushAll writes every minute being built (at shutdown).
func (s *Sampler) flushAll() {
	s.mu.Lock()
	for _, u := range s.ring {
		u.flush()
	}
	s.mu.Unlock()
	s.persist(context.Background(), s.opts.Clock.Now())
}

// Interval returns the sampling interval.
func (s *Sampler) Interval() time.Duration { return s.opts.Interval }

// Run fills the buffers from the store (once) and samples until ctx is
// done; the minutes in progress are written when it ends.
func (s *Sampler) Run(ctx context.Context) {
	s.restore.Do(func() { s.Restore(ctx) })
	t := s.opts.Clock.NewTicker(s.opts.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.flushAll()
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
			r = s.newSeries(v.ID)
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
	s.persist(ctx, now)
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
	Range7d  Range = "7d"
	Range30d Range = "30d"
)

// Long reports whether the range reads the store (7d, 30d).
func (r Range) Long() bool { return r == Range7d || r == Range30d }

// Step is the bucket a long range aggregates the stored minutes to.
func (r Range) Step() time.Duration {
	if r == Range30d {
		return time.Hour
	}
	return 10 * time.Minute
}

// ParseRange validates a range parameter; "" is the default, one hour.
func ParseRange(v string) (Range, bool) {
	switch Range(v) {
	case "":
		return Range1h, true
	case Range15m, Range1h, Range6h, Range24h, Range7d, Range30d:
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
	case Range7d:
		return 7 * 24 * time.Hour
	case Range30d:
		return 30 * 24 * time.Hour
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
	out := make([]core.Stats, 0, len(pts)+len(u.seed))
	if src == u.fine {
		out = append(out, seedBefore(u, from)...)
	}
	for _, p := range pts {
		if !p.Time.Before(from) {
			out = append(out, p)
		}
	}
	return out, step
}

// seedBefore returns the unit's seed minutes from from up to its first
// fine sample.
func seedBefore(u *series, from time.Time) []core.Stats {
	var first time.Time
	if u.fine.n > 0 {
		first = u.fine.buf[u.fine.start].Time
	}
	var out []core.Stats
	for _, p := range u.seed {
		if !p.Time.Before(from) && (first.IsZero() || p.Time.Before(first)) {
			out = append(out, p)
		}
	}
	return out
}

// SeededUntil returns the time of the last seed minute a 15m or 1h series
// of the unit includes (zero when none): before it, points are a minute
// apart.
func (s *Sampler) SeededUntil(id core.UnitID, r Range) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.ring[id]
	if !ok || (r != Range15m && r != Range1h) {
		return time.Time{}
	}
	seed := seedBefore(u, s.opts.Clock.Now().Add(-r.window()))
	if len(seed) == 0 {
		return time.Time{}
	}
	return seed[len(seed)-1].Time
}

// LongSeries returns a unit's stored minutes for 7d or 30d aggregated to
// r.Step(): per bucket the mean CPU, the maximum memory and the last CPU
// seconds and process count. The bucket in progress is left out, so the
// result changes only when a bucket closes (SPEC-0019 3.7); end is its
// start (the end of the data).
func (s *Sampler) LongSeries(ctx context.Context, id core.UnitID, r Range) (pts []core.Stats, end time.Time, err error) {
	step := r.Step()
	end = s.opts.Clock.Now().Truncate(step)
	if s.opts.Store == nil {
		return []core.Stats{}, end, nil
	}
	rows, err := s.opts.Store.UnitBuckets(ctx, id.String(), step, end.Add(-r.window()), end)
	if err != nil {
		return nil, end, err
	}
	pts = make([]core.Stats, 0, len(rows))
	for _, m := range rows {
		pts = append(pts, core.Stats{Time: m.Minute, CPUPercent: m.CPU, RSSBytes: m.RSSMax, CPUSeconds: m.CPUSeconds, Processes: m.Processes})
	}
	return pts, end, nil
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
		pts := seedBefore(r, from)
		for i := 0; i < fine.n; i++ {
			pts = append(pts, fine.buf[(fine.start+i)%len(fine.buf)])
		}
		for _, smp := range pts {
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
