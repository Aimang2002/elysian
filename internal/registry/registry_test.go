package registry

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/events"
	"github.com/Aimang2002/elysian/internal/probe"
)

type fakeProvider struct{ autoRepair bool }

func (fakeProvider) Kind() string { return "fake" }
func (fakeProvider) Validate(s core.RawSpec) error {
	if _, ok := s.Config["fake"]; !ok {
		v := &core.ValidationError{}
		v.Add("fake.cmd", "required")
		return v.Err()
	}
	return nil
}
func (fakeProvider) Schema() core.JSONSchema { return nil }
func (fakeProvider) Observe(context.Context, core.Ref) (core.Observation, error) {
	return core.Observation{}, nil
}
func (fakeProvider) Start(context.Context, core.Ref, core.StartOptions) error { return nil }
func (fakeProvider) Stop(context.Context, core.Ref, core.StopOptions) error   { return nil }
func (f fakeProvider) Defaults() core.ProviderDefaults {
	return core.ProviderDefaults{AutoRepair: f.autoRepair}
}

func providers() *core.Registry[core.Provider] {
	r := core.NewRegistry[core.Provider]("provider")
	_ = r.Register("fake", fakeProvider{autoRepair: true})
	return r
}

func unit(name string, deps ...string) core.Unit {
	u := core.Unit{APIVersion: core.APIVersion, Kind: core.KindUnit, Metadata: core.Metadata{Name: name},
		Spec: core.Spec{Provider: "fake", Enabled: true, Config: map[string]any{"fake": map[string]any{}}}}
	for _, d := range deps {
		u.Spec.DependsOn = append(u.Spec.DependsOn, core.Dependency{Unit: d})
	}
	return u
}

func TestValidator(t *testing.T) {
	v := NewValidator("local", providers(), probe.NewRegistry(core.SystemClock{}))
	ok := unit("a")
	ok.Spec.Links = []core.Link{{Title: "web", URL: "http://127.0.0.1:8080/"}, {Title: "docs", URL: "https://example.test/x"}}
	if err := v.ValidateUnit(ok, []core.Unit{ok}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		mod   func(*core.Unit)
		field string
	}{
		{"unknown provider", func(u *core.Unit) { u.Spec.Provider = "docker" }, "spec.provider"},
		{"provider error", func(u *core.Unit) { u.Spec.Config = nil }, "spec.fake.cmd"},
		{"no probe type", func(u *core.Unit) { u.Spec.Health = &core.HealthSpec{} }, "spec.health.type"},
		{"unknown probe", func(u *core.Unit) { u.Spec.Health = &core.HealthSpec{Type: "grpc"} }, "spec.health.type"},
		{"probe error", func(u *core.Unit) { u.Spec.Health = &core.HealthSpec{Type: "tcp"} }, "spec.health.port"},
		{"bad on_unhealthy", func(u *core.Unit) {
			u.Spec.Health = &core.HealthSpec{Type: "tcp", OnUnhealthy: "reboot", Config: map[string]any{"port": 1}}
		}, "spec.health.on_unhealthy"},
		{"tiny interval", func(u *core.Unit) {
			u.Spec.Health = &core.HealthSpec{Type: "tcp", Interval: core.Duration(time.Millisecond), Config: map[string]any{"port": 1}}
		}, "spec.health.interval"},
		{"unknown dependency", func(u *core.Unit) { u.Spec.DependsOn = []core.Dependency{{Unit: "zzz"}} }, "spec.depends_on.0.unit"},
		{"self dependency", func(u *core.Unit) { u.Spec.DependsOn = []core.Dependency{{Unit: "a"}} }, "spec.depends_on.0.unit"},
		{"bad condition", func(u *core.Unit) { u.Spec.DependsOn = []core.Dependency{{Unit: "b", Condition: "ready"}} }, "spec.depends_on.0.condition"},
		{"other node", func(u *core.Unit) { u.Spec.DependsOn = []core.Dependency{{Unit: "vps/fake/b"}} }, "spec.depends_on.0.unit"},
		// SPEC-0013 B2.4: links are web addresses only.
		{"javascript link", func(u *core.Unit) { u.Spec.Links = []core.Link{{Title: "x", URL: "javascript:alert(1)"}} }, "spec.links.0.url"},
		{"file link", func(u *core.Unit) {
			u.Spec.Links = []core.Link{{Title: "ok", URL: "https://example.test/"}, {Title: "x", URL: "file:///etc/passwd"}}
		}, "spec.links.1.url"},
		{"link without host", func(u *core.Unit) { u.Spec.Links = []core.Link{{Title: "x", URL: "http:///nohost"}} }, "spec.links.0.url"},
	}
	for _, c := range cases {
		u := unit("a")
		c.mod(&u)
		err := v.ValidateUnit(u, []core.Unit{u, unit("b")})
		if err == nil || !strings.Contains(err.Error(), c.field+":") {
			t.Errorf("%s: want error on %s, got %v", c.name, c.field, err)
		}
	}
	a, b, c := unit("a", "c"), unit("b", "a"), unit("c", "b")
	err := v.ValidateUnit(a, []core.Unit{a, b, c})
	if !core.IsCode(err, core.CodeDependencyCycle) || !strings.Contains(err.Error(), "a -> c -> b -> a") {
		t.Fatalf("cycle: %v", err)
	}
}

type memIntents struct{ m map[core.UnitID]core.Intent }

func (s *memIntents) LoadIntents(context.Context) (map[core.UnitID]core.Intent, error) {
	return s.m, nil
}
func (s *memIntents) SaveIntent(_ context.Context, id core.UnitID, i core.Intent) error {
	s.m[id] = i
	return nil
}
func (s *memIntents) DeleteIntent(_ context.Context, id core.UnitID) error {
	delete(s.m, id)
	return nil
}
func (s *memIntents) ClearIntents(context.Context) error {
	s.m = map[core.UnitID]core.Intent{}
	return nil
}

func TestUnitsStateAndEvents(t *testing.T) {
	bus := events.NewBus(core.SystemClock{}, 0, nil)
	sub := bus.Subscribe("t", 100, nil)
	defer sub.Close()
	store := &memIntents{m: map[core.UnitID]core.Intent{}}
	us := NewUnits(Options{Node: "local", Providers: providers(), Bus: bus, Intents: store, Clock: core.SystemClock{}}, nil)

	u := unit("svc")
	u.Spec.Health = &core.HealthSpec{Type: "tcp", Config: map[string]any{"port": 1}}
	id, isNew := us.Upsert(u)
	if !isNew || id.String() != "local/fake/svc" {
		t.Fatalf("upsert %v %v", id, isNew)
	}
	v, _ := us.Get(id)
	if v.Status.Intent != core.IntentRunning || v.Status.Health != core.HealthUnknown || v.Status.Sync != core.SyncDrifted || !v.AutoRepair {
		t.Fatalf("initial %+v", v)
	}
	if !v.Capabilities.Has(core.CapStart) || v.Capabilities.Has(core.CapLogs) {
		t.Fatalf("caps %v", v.Capabilities)
	}
	us.Observe(core.Observation{ID: id, Phase: core.PhaseRunning, PID: 42})
	if v, _ = us.Get(id); v.Status.Sync != core.SyncConverging {
		t.Fatalf("running, health unknown: %s", v.Status.Sync)
	}
	us.SetHealth(id, core.HealthHealthy, "")
	if v, _ = us.Get(id); v.Status.Sync != core.SyncOK {
		t.Fatalf("healthy: %s", v.Status.Sync)
	}
	// Manual stop of an enabled unit is held, not drifted.
	if err := us.SetIntent(context.Background(), id, core.IntentStopped, "user:admin"); err != nil {
		t.Fatal(err)
	}
	us.Observe(core.Observation{ID: id, Phase: core.PhaseStopped})
	if v, _ = us.Get(id); v.Status.Sync != core.SyncHeld {
		t.Fatalf("manual stop: %s", v.Status.Sync)
	}
	if store.m[id] != core.IntentStopped {
		t.Fatal("intent not persisted")
	}

	var types []core.EventType
	for len(sub.C()) > 0 {
		types = append(types, (<-sub.C()).Type)
	}
	want := map[core.EventType]bool{core.EventUnitSpecChanged: true, core.EventUnitPhaseChanged: true, core.EventUnitSyncChanged: true, core.EventUnitHealthChanged: true}
	for _, ty := range types {
		delete(want, ty)
	}
	if len(want) != 0 {
		t.Fatalf("missing events %v in %v", want, types)
	}

	// A persisted intent wins over enabled for a re-created table.
	us2 := NewUnits(Options{Node: "local", Providers: providers(), Clock: core.SystemClock{}}, store.m)
	id2, _ := us2.Upsert(unit("svc"))
	if v, _ := us2.Get(id2); v.Status.Intent != core.IntentStopped {
		t.Fatalf("persisted intent ignored: %s", v.Status.Intent)
	}

	// auto_repair overrides the provider default.
	off := false
	u3 := unit("manual")
	u3.Spec.AutoRepair = &off
	id3, _ := us.Upsert(u3)
	if v, _ := us.Get(id3); v.AutoRepair {
		t.Fatal("auto_repair override ignored")
	}
	us.Remove(context.Background(), id3)
	if _, ok := us.Get(id3); ok {
		t.Fatal("unit not removed")
	}
	if _, ok := us.GetByName("svc"); !ok || len(us.List()) != 1 {
		t.Fatal("lookup by name / list")
	}
}

func TestNewInstanceStartsWithUnknownHealth(t *testing.T) {
	bus := events.NewBus(core.SystemClock{}, 0, nil)
	us := NewUnits(Options{Node: "local", Providers: providers(), Bus: bus, Intents: &memIntents{m: map[core.UnitID]core.Intent{}}, Clock: core.SystemClock{}}, nil)
	u := unit("svc")
	u.Spec.Health = &core.HealthSpec{Type: "tcp", Config: map[string]any{"port": 1}}
	id, _ := us.Upsert(u)
	t0 := time.Now()
	us.Observe(core.Observation{ID: id, Phase: core.PhaseRunning, PID: 42, StartedAt: t0})
	us.SetHealth(id, core.HealthHealthy, "")
	// The same instance observed again keeps its health.
	us.Observe(core.Observation{ID: id, Phase: core.PhaseRunning, PID: 42, StartedAt: t0})
	if v, _ := us.Get(id); v.Status.Health != core.HealthHealthy {
		t.Fatalf("same instance lost its health: %s", v.Status.Health)
	}
	// A restarted instance does not inherit the old result.
	us.Observe(core.Observation{ID: id, Phase: core.PhaseRunning, PID: 43, StartedAt: t0.Add(time.Second)})
	if v, _ := us.Get(id); v.Status.Health != core.HealthUnknown || v.Status.Sync != core.SyncConverging {
		t.Fatalf("new instance: health %s sync %s", v.Status.Health, v.Status.Sync)
	}
}

// manualClock is a core.Clock whose time and timers the test drives.
type manualClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*manualTimer
}

type manualTimer struct {
	at      time.Time
	f       func()
	stopped bool
}

func (t *manualTimer) Stop() bool { t.stopped = true; return true }

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualClock) AfterFunc(d time.Duration, f func()) core.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &manualTimer{at: c.now.Add(d), f: f}
	c.timers = append(c.timers, t)
	return t
}

func (c *manualClock) NewTicker(d time.Duration) core.Ticker { return core.SystemClock{}.NewTicker(d) }

// advance moves time forward and fires due timers.
func (c *manualClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []*manualTimer
	rest := c.timers[:0]
	for _, t := range c.timers {
		if !t.stopped && !t.at.After(c.now) {
			due = append(due, t)
		} else {
			rest = append(rest, t)
		}
	}
	c.timers = rest
	c.mu.Unlock()
	for _, t := range due {
		t.f()
	}
}

func TestFlappingAndDriftKinds(t *testing.T) {
	clk := &manualClock{now: time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)}
	bus := events.NewBus(core.SystemClock{}, 0, nil)
	us := NewUnits(Options{Node: "local", Providers: providers(), Bus: bus, Intents: &memIntents{m: map[core.UnitID]core.Intent{}},
		Clock: clk, FlapRestarts: 3, FlapWindow: 10 * time.Minute}, nil)
	id, _ := us.Upsert(unit("svc"))
	obs := func(restarts int, phase core.Phase) core.Status {
		us.Observe(core.Observation{ID: id, Phase: phase, PID: 10 + restarts, StartedAt: clk.Now(), Restarts: restarts, ObservedAt: clk.Now()})
		v, _ := us.Get(id)
		return v.Status
	}
	// Restarts the manager found already counted are not recent.
	if s := obs(236, core.PhaseRunning); s.Flapping || s.RecentRestarts != 0 {
		t.Fatalf("historical restarts counted: %+v", s)
	}
	clk.advance(time.Minute)
	obs(237, core.PhaseBackoff)
	clk.advance(time.Minute)
	if s := obs(238, core.PhaseRunning); s.Flapping {
		t.Fatalf("two restarts are not flapping: %+v", s)
	}
	clk.advance(time.Minute)
	s := obs(239, core.PhaseRunning)
	if !s.Flapping || s.RecentRestarts != 3 || s.RestartWindowSeconds != 600 || s.Sync != core.SyncOK {
		t.Fatalf("three restarts in ten minutes, running between crashes: %+v", s)
	}
	// No observation arrives once it calms down; the timer clears the flag.
	clk.advance(8 * time.Minute)
	if v, _ := us.Get(id); !v.Status.Flapping {
		t.Fatal("cleared too early")
	}
	clk.advance(3 * time.Minute)
	if v, _ := us.Get(id); v.Status.Flapping || v.Status.RecentRestarts != 0 {
		t.Fatalf("not cleared after the window: %+v", v.Status)
	}

	// A running unit whose intent is stopped is drifted with drift
	// should_stop; a stopped one whose intent is running is should_run.
	if err := us.SetIntent(context.Background(), id, core.IntentStopped, "test"); err != nil {
		t.Fatal(err)
	}
	if v, _ := us.Get(id); v.Status.Sync != core.SyncDrifted || v.Status.Drift != core.DriftShouldStop {
		t.Fatalf("running but should stop: %+v", v.Status)
	}
	_ = us.SetIntent(context.Background(), id, core.IntentRunning, "test")
	obs(239, core.PhaseStopped)
	if v, _ := us.Get(id); v.Status.Drift != core.DriftShouldRun {
		t.Fatalf("stopped but should run: %+v", v.Status)
	}
	// A provider that cannot observe the unit: unknown, not drifted, and
	// not flapping however it restarted before.
	for n := 240; n <= 242; n++ {
		clk.advance(10 * time.Second)
		obs(n, core.PhaseRunning)
	}
	if v, _ := us.Get(id); !v.Status.Flapping {
		t.Fatalf("three restarts: %+v", v.Status)
	}
	us.Observe(core.Observation{ID: id, Phase: core.PhaseUnknown, ProviderUnavailable: true, ObservedAt: clk.Now()})
	if v, _ := us.Get(id); v.Status.Sync != core.SyncUnknown || v.Status.Drift != "" || v.Status.Flapping || v.Status.RecentRestarts != 0 {
		t.Fatalf("provider unavailable: %+v", v.Status)
	}
	// That observation has no counter (0); it must not reset the baseline,
	// or the next real counter would count 242 restarts as just happened.
	// The restarts from before the outage count again.
	clk.advance(10 * time.Second)
	if s := obs(243, core.PhaseRunning); s.RecentRestarts != 4 || !s.Flapping {
		t.Fatalf("restarts after an unknown observation: %+v", s)
	}
}
