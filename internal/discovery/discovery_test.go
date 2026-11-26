package discovery

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/events"
	"github.com/Aimang2002/operations/internal/registry"
	"github.com/Aimang2002/operations/internal/store/sqlite"
)

// fakeProvider discovers a settable list and signals changes.
type fakeProvider struct {
	mu    sync.Mutex
	items []core.Discovered
	err   error
	calls int
	ch    chan struct{}
}

func (f *fakeProvider) Kind() string                    { return "fake" }
func (f *fakeProvider) Validate(core.RawSpec) error     { return nil }
func (f *fakeProvider) Schema() core.JSONSchema         { return nil }
func (f *fakeProvider) Defaults() core.ProviderDefaults { return core.ProviderDefaults{} }
func (f *fakeProvider) Observe(_ context.Context, r core.Ref) (core.Observation, error) {
	return core.Observation{ID: r.ID, Phase: core.PhaseRunning}, nil
}
func (f *fakeProvider) Start(context.Context, core.Ref, core.StartOptions) error { return nil }
func (f *fakeProvider) Stop(context.Context, core.Ref, core.StopOptions) error   { return nil }
func (f *fakeProvider) DiscoveryChanges() <-chan struct{}                        { return f.ch }
func (f *fakeProvider) Discover(context.Context) ([]core.Discovered, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return append([]core.Discovered(nil), f.items...), f.err
}
func (f *fakeProvider) set(err error, names ...string) {
	f.mu.Lock()
	f.items, f.err = nil, err
	for _, n := range names {
		f.items = append(f.items, core.Discovered{Provider: "fake", Name: n, Ref: map[string]any{"id": n}, SuggestedName: n,
			Suggested: map[string]any{"enabled": true, "fake": map[string]any{"id": n}}, Attributes: map[string]string{"k": n}})
	}
	f.mu.Unlock()
	f.ch <- struct{}{}
}

func TestInboxFollowsProviderUnitsAndIgnoreList(t *testing.T) {
	store, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "ops.db"), core.SystemClock{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	providers := core.NewRegistry[core.Provider]("provider")
	fp := &fakeProvider{ch: make(chan struct{}, 1)}
	_ = providers.Register("fake", fp)
	bus := events.NewBus(core.SystemClock{}, 0, nil)
	sub := bus.Subscribe("test", 100, events.TypeFilter(core.EventDiscoveredChanged))
	units := registry.NewUnits(registry.Options{Node: "local", Providers: providers, Bus: bus, Intents: store, Clock: core.SystemClock{}}, nil)
	s := New(Options{Providers: providers, Units: units, Store: store, Bus: bus, Debounce: 10 * time.Millisecond, Intervals: map[string]time.Duration{"fake": time.Hour}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = s.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	wait := func(what string, cond func(Inbox) bool) Inbox {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if in := s.Snapshot("", true); cond(in) {
				return in
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("inbox never %s: %+v", what, s.Snapshot("", true))
		return Inbox{}
	}
	count := func(n int) func(Inbox) bool { return func(in Inbox) bool { return in.Count == n } }
	nextEvent := func() core.Event {
		t.Helper()
		select {
		case ev := <-sub.C():
			return ev
		case <-time.After(5 * time.Second):
			t.Fatal("no discovered.changed")
		}
		return core.Event{}
	}

	fp.set(nil, "a", "b", "c")
	wait("three", count(3))
	if ev := nextEvent(); ev.Data["count"] == nil {
		t.Fatalf("event %+v", ev)
	}
	// The same content again publishes nothing.
	fp.mu.Lock()
	calls := fp.calls
	fp.mu.Unlock()
	fp.set(nil, "a", "b", "c")
	wait("asked again", func(Inbox) bool { fp.mu.Lock(); defer fp.mu.Unlock(); return fp.calls > calls })
	select {
	case ev := <-sub.C():
		// Only the first set may still be in flight.
		if ev.Data["count"] != 3 {
			t.Fatalf("unexpected event %+v", ev)
		}
	case <-time.After(100 * time.Millisecond):
	}

	// A unit referencing b takes it out; ignoring c too.
	units.Upsert(core.Unit{Metadata: core.Metadata{Name: "bee"}, Spec: core.Spec{Provider: "fake", Config: map[string]any{"fake": map[string]any{"id": "b"}}}})
	s.publishIfChanged()
	wait("without the managed object", count(2))
	if err := s.Ignore(context.Background(), core.ObjectRef{Provider: "fake", Name: "c"}, "user:u1"); err != nil {
		t.Fatal(err)
	}
	in := wait("without the ignored object", count(1))
	if len(in.Ignored) != 1 || !in.Ignored[0].Present || in.Ignored[0].Actor != "user:u1" {
		t.Fatalf("ignored %+v", in.Ignored)
	}
	if _, st, id := s.Lookup(core.ObjectRef{Provider: "fake", Name: "b"}); st != Adopted || id.Name != "bee" {
		t.Fatalf("lookup b: %v %v", st, id)
	}
	// Removed and recreated: still ignored (by name).
	fp.set(nil, "a", "b")
	wait("c gone", func(in Inbox) bool { return len(in.Ignored) == 1 && !in.Ignored[0].Present })
	fp.set(nil, "a", "b", "c")
	wait("c back, still ignored", func(in Inbox) bool { return in.Count == 1 && in.Ignored[0].Present })

	// The provider fails: the reason code is kept for the inbox.
	fp.set(&core.ReasonError{Code: "docker_unavailable", Params: map[string]string{"cause": "timeout"}, Err: errors.New("x")})
	in = wait("unavailable", func(in Inbox) bool { return len(in.Providers) == 1 && !in.Providers[0].Available })
	if in.Providers[0].ReasonCode != "docker_unavailable" || in.Providers[0].ReasonParams["cause"] != "timeout" || in.Count != 0 {
		t.Fatalf("unavailable %+v", in)
	}

	// Building and checking a unit to adopt.
	fp.set(nil, "Dee")
	wait("Dee", count(1))
	name := "dee"
	u := BuildUnit(core.Discovered{Provider: "fake", Name: "Dee", SuggestedName: "dee", Suggested: map[string]any{"enabled": true, "fake": map[string]any{"id": "Dee"}}},
		Overrides{Title: &name})
	if u.Metadata.Name != "dee" || !u.Spec.Enabled || u.Metadata.Title != "dee" || u.Spec.Config["fake"] == nil {
		t.Fatalf("built %+v", u)
	}
	if se := s.CheckAdopt(core.ObjectRef{Provider: "fake", Name: "Dee"}, u); se != nil {
		t.Fatalf("check %v", se)
	}
	u.Metadata.Name = "bee"
	if se := s.CheckAdopt(core.ObjectRef{Provider: "fake", Name: "Dee"}, u); se == nil || se.Code != core.StepErrDuplicate {
		t.Fatalf("duplicate %v", se)
	}
	u.Metadata.Name = "Dee"
	if se := s.CheckAdopt(core.ObjectRef{Provider: "fake", Name: "Dee"}, u); se == nil || se.Code != core.StepErrInvalidName {
		t.Fatalf("invalid %v", se)
	}
	if se := s.CheckAdopt(core.ObjectRef{Provider: "fake", Name: "gone"}, u); se == nil || se.Code != core.StepErrNotFound {
		t.Fatalf("missing %v", se)
	}
}
