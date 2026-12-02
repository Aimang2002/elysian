package stats

import (
	"context"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/registry"
)

type statProvider struct{ n float64 }

func (*statProvider) Kind() string                { return "s" }
func (*statProvider) Validate(core.RawSpec) error { return nil }
func (*statProvider) Schema() core.JSONSchema     { return nil }
func (*statProvider) Observe(context.Context, core.Ref) (core.Observation, error) {
	return core.Observation{}, nil
}
func (*statProvider) Start(context.Context, core.Ref, core.StartOptions) error { return nil }
func (*statProvider) Stop(context.Context, core.Ref, core.StopOptions) error   { return nil }
func (p *statProvider) Stats(context.Context, core.Ref) (core.Stats, error) {
	p.n++
	return core.Stats{Time: time.Now(), CPUSeconds: p.n, Processes: 1}, nil
}

func TestRingAndSampling(t *testing.T) {
	providers := core.NewRegistry[core.Provider]("provider")
	_ = providers.Register("s", &statProvider{})
	units := registry.NewUnits(registry.Options{Node: "local", Providers: providers, Clock: core.SystemClock{}}, nil)
	id, _ := units.Upsert(core.Unit{Metadata: core.Metadata{Name: "a"}, Spec: core.Spec{Provider: "s"}})
	idle, _ := units.Upsert(core.Unit{Metadata: core.Metadata{Name: "b"}, Spec: core.Spec{Provider: "s"}})
	units.Observe(core.Observation{ID: id, Phase: core.PhaseRunning})
	s := New(Options{Units: units, Providers: providers, Clock: core.SystemClock{}, Keep: 3})
	for i := 0; i < 5; i++ {
		s.SampleOnce(context.Background())
	}
	got := s.Samples(id)
	if len(got) != 3 || got[0].CPUSeconds != 3 || got[2].CPUSeconds != 5 {
		t.Fatalf("samples %+v", got)
	}
	if len(s.Samples(idle)) != 0 {
		t.Fatal("stopped unit sampled")
	}
	units.Remove(context.Background(), id)
	s.SampleOnce(context.Background())
	if len(s.Samples(id)) != 0 {
		t.Fatal("buffer of a removed unit kept")
	}
}

func TestSparklinesBucketsAverageAndGaps(t *testing.T) {
	providers := core.NewRegistry[core.Provider]("provider")
	_ = providers.Register("s", &statProvider{})
	units := registry.NewUnits(registry.Options{Node: "local", Providers: providers, Clock: core.SystemClock{}}, nil)
	busy, _ := units.Upsert(core.Unit{Metadata: core.Metadata{Name: "busy"}, Spec: core.Spec{Provider: "s"}})
	stale, _ := units.Upsert(core.Unit{Metadata: core.Metadata{Name: "stale"}, Spec: core.Spec{Provider: "s"}})
	none, _ := units.Upsert(core.Unit{Metadata: core.Metadata{Name: "none"}, Spec: core.Spec{Provider: "s"}})
	s := New(Options{Units: units, Providers: providers, Clock: core.SystemClock{}, Keep: 360})

	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	from := now.Add(-time.Hour)
	add := func(id core.UnitID, at time.Time, cpu float64) {
		s.mu.Lock()
		defer s.mu.Unlock()
		r, ok := s.ring[id]
		if !ok {
			r = &series{fine: newRing(360), minute: newRing(1440)}
			s.ring[id] = r
		}
		r.add(core.Stats{Time: at, CPUPercent: cpu})
	}
	// Bucket 0 holds two samples (mean 20); bucket 1 none; bucket 2 one;
	// the sample exactly at "now" lands in the last bucket; samples outside
	// the window are ignored.
	add(busy, from.Add(-time.Second), 99)
	add(busy, from, 10)
	add(busy, from.Add(149*time.Second), 30)
	add(busy, from.Add(300*time.Second), 5)
	add(busy, now, 7)
	add(busy, now.Add(time.Second), 99)
	// A unit whose samples are all older than the window is left out.
	add(stale, from.Add(-time.Minute), 50)
	_ = none

	got := s.SparklinesAt(now)
	if len(got) != 1 {
		t.Fatalf("units %d: %v", len(got), got)
	}
	vals := got[busy]
	if len(vals) != SparklinePoints {
		t.Fatalf("%d points", len(vals))
	}
	want := map[int]float64{0: 20, 2: 5, 23: 7}
	for i, v := range vals {
		w, ok := want[i]
		switch {
		case ok && (v == nil || *v != w):
			t.Errorf("bucket %d = %v, want %v", i, v, w)
		case !ok && v != nil:
			t.Errorf("bucket %d = %v, want null (empty bucket)", i, *v)
		}
	}
}

func TestSparklinesUseTheClockAndSampledUnits(t *testing.T) {
	providers := core.NewRegistry[core.Provider]("provider")
	_ = providers.Register("s", &statProvider{})
	units := registry.NewUnits(registry.Options{Node: "local", Providers: providers, Clock: core.SystemClock{}}, nil)
	id, _ := units.Upsert(core.Unit{Metadata: core.Metadata{Name: "a"}, Spec: core.Spec{Provider: "s"}})
	units.Observe(core.Observation{ID: id, Phase: core.PhaseRunning})
	s := New(Options{Units: units, Providers: providers, Clock: core.SystemClock{}})
	if got := s.Sparklines(); len(got) != 0 {
		t.Fatalf("before any sample: %v", got)
	}
	s.SampleOnce(context.Background())
	got := s.Sparklines()[id]
	if len(got) != SparklinePoints || got[SparklinePoints-1] == nil {
		t.Fatalf("the fresh sample belongs in the last bucket: %v", got)
	}
	for _, v := range got[:SparklinePoints-1] {
		if v != nil {
			t.Fatalf("older buckets must be null: %v", got)
		}
	}
}

func TestSparklineWindowNameMatchesTheWindow(t *testing.T) {
	d, err := time.ParseDuration(SparklineWindowName)
	if err != nil || d != SparklineWindow {
		t.Fatalf("%q is not %s", SparklineWindowName, SparklineWindow)
	}
}

// fixedClock is a Clock whose Now is set by the test.
type fixedClock struct{ now time.Time }

func (c *fixedClock) Now() time.Time { return c.now }
func (c *fixedClock) AfterFunc(time.Duration, func()) core.Timer {
	panic("not used")
}
func (c *fixedClock) NewTicker(time.Duration) core.Ticker { panic("not used") }

func seriesSampler(t *testing.T, now time.Time) (*Sampler, *fixedClock, core.UnitID) {
	t.Helper()
	providers := core.NewRegistry[core.Provider]("provider")
	_ = providers.Register("s", &statProvider{})
	units := registry.NewUnits(registry.Options{Node: "local", Providers: providers, Clock: core.SystemClock{}}, nil)
	id, _ := units.Upsert(core.Unit{Metadata: core.Metadata{Name: "a"}, Spec: core.Spec{Provider: "s"}})
	clk := &fixedClock{now: now}
	return New(Options{Units: units, Providers: providers, Clock: clk, Interval: 10 * time.Second}), clk, id
}

func (s *Sampler) addAt(id core.UnitID, st core.Stats) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.ring[id]
	if !ok {
		u = &series{fine: newRing(s.opts.Keep), minute: newRing(s.opts.MinuteKeep)}
		s.ring[id] = u
	}
	u.add(st)
}

func TestMinuteAggregation(t *testing.T) {
	base := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	s, _, id := seriesSampler(t, base.Add(10*time.Minute))
	at := func(min, sec int) time.Time {
		return base.Add(time.Duration(min)*time.Minute + time.Duration(sec)*time.Second)
	}

	// Minute 0: three samples. Minute 1: no samples at all. Minute 2: one sample.
	s.addAt(id, core.Stats{Time: at(0, 5), CPUSeconds: 1, CPUPercent: 10, RSSBytes: 100, Processes: 1})
	s.addAt(id, core.Stats{Time: at(0, 25), CPUSeconds: 2, CPUPercent: 20, RSSBytes: 300, Processes: 2})
	s.addAt(id, core.Stats{Time: at(0, 55), CPUSeconds: 3, CPUPercent: 30, RSSBytes: 200, Processes: 3})
	s.addAt(id, core.Stats{Time: at(2, 15), CPUSeconds: 9, CPUPercent: 7, RSSBytes: 50, Processes: 1})

	pts, step := s.Series(id, Range6h, false)
	if step != time.Minute {
		t.Fatalf("step %v", step)
	}
	// Minute 0 is over (a sample of minute 2 arrived); minute 2 is still being built (now is minute 10, so it closes).
	if len(pts) != 2 {
		t.Fatalf("points %+v", pts)
	}
	p := pts[0]
	if !p.Time.Equal(at(0, 0)) || p.CPUPercent != 20 || p.RSSBytes != 300 || p.CPUSeconds != 3 || p.Processes != 3 {
		t.Fatalf("minute 0: mean cpu, max rss, last cpu_seconds and processes expected: %+v", p)
	}
	if !pts[1].Time.Equal(at(2, 0)) {
		t.Fatalf("the empty minute 1 must have no point, got %+v", pts)
	}
	if gap := pts[1].Time.Sub(pts[0].Time); gap != 2*time.Minute {
		t.Fatalf("gap %v", gap)
	}
}

func TestMinuteIsWrittenOnlyWhenOver(t *testing.T) {
	base := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	s, clk, id := seriesSampler(t, base.Add(30*time.Second))
	s.addAt(id, core.Stats{Time: base.Add(5 * time.Second), CPUPercent: 4})
	if pts, _ := s.Series(id, Range24h, false); len(pts) != 0 {
		t.Fatalf("a minute still in progress must not be written: %+v", pts)
	}
	clk.now = base.Add(61 * time.Second)
	if pts, _ := s.Series(id, Range24h, false); len(pts) != 1 || pts[0].CPUPercent != 4 {
		t.Fatalf("closed minute: %+v", pts)
	}
}

func TestSeriesRanges(t *testing.T) {
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	s, _, id := seriesSampler(t, now)
	// One fine sample every 10 s for the last 90 minutes, cpu = minutes ago (to tell them apart).
	for ago := 90 * 60; ago >= 0; ago -= 10 {
		s.opts.Keep = 100000
		s.addAt(id, core.Stats{Time: now.Add(-time.Duration(ago) * time.Second), CPUPercent: float64(ago)})
	}
	count := func(r Range, all bool) ([]core.Stats, time.Duration) { return s.Series(id, r, all) }

	p15, step := count(Range15m, false)
	if step != 10*time.Second || p15[0].Time.Before(now.Add(-15*time.Minute)) || len(p15) != 15*6+1 {
		t.Fatalf("15m: %d points from %v, step %v", len(p15), p15[0].Time, step)
	}
	p1h, step := count(Range1h, false)
	if step != 10*time.Second || len(p1h) != 60*6+1 {
		t.Fatalf("1h: %d points step %v", len(p1h), step)
	}
	// 6h and 24h read the minute buffer: the 90 finished minutes (the current one is still being built).
	for _, r := range []Range{Range6h, Range24h} {
		pts, step := count(r, false)
		if step != time.Minute || len(pts) != 90 {
			t.Fatalf("%s: %d points step %v", r, len(pts), step)
		}
		if got := pts[1].Time.Sub(pts[0].Time); got != time.Minute {
			t.Fatalf("%s: spacing %v", r, got)
		}
	}
	// Without a range: the whole fine buffer, the fine step.
	all, step := count(Range1h, true)
	if step != 10*time.Second || len(all) != 90*6+1 {
		t.Fatalf("default: %d points step %v", len(all), step)
	}
	// An unknown unit has no points but a granularity.
	if pts, step := s.Series(core.UnitID{Node: "local", Provider: "s", Name: "none"}, Range6h, false); len(pts) != 0 || step != time.Minute {
		t.Fatal("unknown unit")
	}
}

func TestMinuteRingKeepsTwentyFourHours(t *testing.T) {
	s, clk, id := seriesSampler(t, time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC))
	start := clk.now.Add(-30 * time.Hour)
	for m := 0; m < 30*60; m++ {
		s.addAt(id, core.Stats{Time: start.Add(time.Duration(m) * time.Minute), CPUPercent: 1})
	}
	pts, _ := s.Series(id, Range24h, false)
	if len(pts) < 1439 || len(pts) > 1440 {
		t.Fatalf("24h of minutes expected, got %d", len(pts))
	}
	s.mu.Lock()
	n := s.ring[id].minute.n
	s.mu.Unlock()
	if n != 1440 {
		t.Fatalf("the ring holds %d points, want its capacity 1440", n)
	}
	for _, v := range []string{"", "15m", "1h", "6h", "24h"} {
		if _, ok := ParseRange(v); !ok {
			t.Errorf("%q rejected", v)
		}
	}
	if r, _ := ParseRange(""); r != Range1h {
		t.Error("default range")
	}
	for _, v := range []string{"2h", "1H", "abc", "0"} {
		if _, ok := ParseRange(v); ok {
			t.Errorf("%q accepted", v)
		}
	}
}

func TestLatest(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	s, _, id := seriesSampler(t, now)
	other := core.UnitID{Node: "local", Provider: "s", Name: "old"}
	s.addAt(id, core.Stats{Time: now.Add(-20 * time.Second), CPUPercent: 1})
	s.addAt(id, core.Stats{Time: now.Add(-5 * time.Second), CPUPercent: 2})
	s.addAt(other, core.Stats{Time: now.Add(-time.Hour), CPUPercent: 3})
	got := s.Latest(30 * time.Second)
	if len(got) != 1 || got[id].CPUPercent != 2 {
		t.Fatalf("latest %+v", got)
	}
}
