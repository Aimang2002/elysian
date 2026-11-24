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
