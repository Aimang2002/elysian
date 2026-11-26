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
			r = &ring{buf: make([]core.Stats, 360)}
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
