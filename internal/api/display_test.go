package api_test

import (
	"context"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// fakeProvider is a provider the API has never heard of. It declares its
// own display information and reports resource usage, so the tests below
// show that clients need no change to present a new source.
type fakeProvider struct {
	display *core.Display
}

func (*fakeProvider) Kind() string                { return "fake" }
func (*fakeProvider) Validate(core.RawSpec) error { return nil }
func (*fakeProvider) Schema() core.JSONSchema     { return nil }
func (*fakeProvider) Observe(context.Context, core.Ref) (core.Observation, error) {
	return core.Observation{Phase: core.PhaseRunning, ObservedAt: time.Now()}, nil
}
func (*fakeProvider) Start(context.Context, core.Ref, core.StartOptions) error { return nil }
func (*fakeProvider) Stop(context.Context, core.Ref, core.StopOptions) error   { return nil }
func (*fakeProvider) Stats(context.Context, core.Ref) (core.Stats, error) {
	return core.Stats{Time: time.Now(), CPUPercent: 12.5, Processes: 1}, nil
}

// displayProvider is fakeProvider with a declared display.
type displayProvider struct{ fakeProvider }

func (p *displayProvider) Display() core.Display { return *p.display }

func providerItems(t *testing.T, c *client) map[string]map[string]any {
	t.Helper()
	r := c.do("GET", "/providers", nil, nil)
	if r.status != 200 {
		t.Fatalf("providers: %d %s", r.status, r.raw)
	}
	out := map[string]map[string]any{}
	for _, it := range r.body["items"].([]any) {
		m := it.(map[string]any)
		out[m["kind"].(string)] = m
	}
	return out
}

func TestProvidersCarryTheirOwnDisplay(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	want := core.Display{Code: "FAKE", Title: "假来源", Icon: "bolt", Order: 5}
	if err := e.app.Providers.Register("fake", &displayProvider{fakeProvider{display: &want}}); err != nil {
		t.Fatal(err)
	}
	items := providerItems(t, admin)

	d := func(kind string) map[string]any {
		m, ok := items[kind]["display"].(map[string]any)
		if !ok {
			t.Fatalf("%s has no display: %v", kind, items[kind])
		}
		return m
	}
	if got := d("fake"); got["code"] != "FAKE" || got["title"] != "假来源" || got["icon"] != "bolt" || got["order"] != float64(5) {
		t.Fatalf("a fake provider's display must show up unchanged, got %v", got)
	}
	if got := d("process"); got["code"] != "PROC" || got["title"] != "程序与脚本" || got["icon"] != "terminal" || got["order"] != float64(20) {
		t.Fatalf("process display %v", got)
	}
	if got := d("docker"); got["code"] != "DOCKER" || got["title"] != "Docker 容器" || got["icon"] != "docker" || got["order"] != float64(10) {
		t.Fatalf("docker display %v", got)
	}

	// Items come back in board order, so clients can render them as they are.
	r := admin.do("GET", "/providers", nil, nil)
	var orders []float64
	for _, it := range r.body["items"].([]any) {
		orders = append(orders, it.(map[string]any)["display"].(map[string]any)["order"].(float64))
	}
	if !sort.Float64sAreSorted(orders) {
		t.Fatalf("providers not in display order: %v", orders)
	}

	// Every declared code is short, upper case and non-empty.
	for kind, it := range items {
		code := it["display"].(map[string]any)["code"].(string)
		if code == "" || len([]rune(code)) > 6 || code != strings.ToUpper(code) {
			t.Errorf("%s: bad display code %q", kind, code)
		}
	}
}

func TestProviderWithoutDisplayGetsADefault(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	if err := e.app.Providers.Register("fake", &fakeProvider{}); err != nil {
		t.Fatal(err)
	}
	got := providerItems(t, admin)["fake"]["display"].(map[string]any)
	if got["code"] != "FAKE" || got["title"] != "fake" || got["icon"] != "" || got["order"] != float64(core.DisplayDefaultOrder) {
		t.Fatalf("default display %v", got)
	}
}

func TestSparklinesEndpoint(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	ro := e.client(e.token(core.ScopeRead, core.TokenKindToken))
	if r := e.client("").do("GET", "/stats/sparklines", nil, nil); r.status != 401 {
		t.Fatalf("anonymous: %d", r.status)
	}
	// Nothing sampled yet: an empty object, never null.
	r := ro.do("GET", "/stats/sparklines", nil, nil)
	if r.status != 200 || r.body["window"] != "1h" || r.body["points"] != float64(24) {
		t.Fatalf("sparklines %d %s", r.status, r.raw)
	}
	if m, ok := r.body["units"].(map[string]any); !ok || len(m) != 0 {
		t.Fatalf("units must be an empty object: %s", r.raw)
	}

	if err := e.app.Providers.Register("fake", &fakeProvider{}); err != nil {
		t.Fatal(err)
	}
	id, _ := e.app.Units.Upsert(core.Unit{Metadata: core.Metadata{Name: "spark"}, Spec: core.Spec{Provider: "fake", Enabled: true}})
	e.app.Units.Observe(core.Observation{ID: id, Phase: core.PhaseRunning, ObservedAt: time.Now()})
	deadline := time.Now().Add(15 * time.Second)
	for {
		r = admin.do("GET", "/stats/sparklines", nil, nil)
		if vals, ok := r.body["units"].(map[string]any)["local/fake/spark"].([]any); ok {
			if len(vals) != 24 {
				t.Fatalf("want 24 points, got %d", len(vals))
			}
			last := vals[23]
			if f, ok := last.(float64); !ok || f != 12.5 {
				t.Fatalf("the newest bucket averages the samples: %v", vals)
			}
			if vals[0] != nil {
				t.Fatalf("buckets without samples are null: %v", vals)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no sparkline for the sampled unit: %s", r.raw)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func TestUnitStatsRanges(t *testing.T) {
	e := newEnv(t, nil)
	ro := e.client(e.token(core.ScopeRead, core.TokenKindToken))
	if err := e.app.Providers.Register("fake", &fakeProvider{}); err != nil {
		t.Fatal(err)
	}
	id, _ := e.app.Units.Upsert(core.Unit{Metadata: core.Metadata{Name: "ranged"}, Spec: core.Spec{Provider: "fake", Enabled: true}})
	e.app.Units.Observe(core.Observation{ID: id, Phase: core.PhaseRunning, ObservedAt: time.Now()})
	const path = "/units/local/fake/ranged/stats"

	deadline := time.Now().Add(15 * time.Second)
	var def resp
	for {
		def = ro.do("GET", path, nil, nil)
		if s, _ := def.body["samples"].([]any); len(s) >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no samples: %s", def.raw)
		}
		time.Sleep(200 * time.Millisecond)
	}
	// No range: what it always was (the whole fine buffer, the sampling interval), plus the range served.
	if def.body["range"] != "1h" || def.body["interval"] != "1s" {
		t.Fatalf("default response %s", def.raw)
	}
	for rng, want := range map[string]string{"15m": "1s", "1h": "1s", "6h": "1m", "24h": "1m", "7d": "10m", "30d": "1h"} {
		r := ro.do("GET", path+"?range="+rng, nil, nil)
		if r.status != 200 || r.body["range"] != rng || r.body["interval"] != want {
			t.Fatalf("range %s: %d %s", rng, r.status, r.raw)
		}
		samples, ok := r.body["samples"].([]any)
		if !ok {
			t.Fatalf("range %s: samples must be an array: %s", rng, r.raw)
		}
		// The fine ranges have the samples; the minute ranges only the minutes that are over.
		if (rng == "15m" || rng == "1h") && len(samples) < 2 {
			t.Fatalf("range %s: %s", rng, r.raw)
		}
	}
	week := ro.do("GET", path+"?range=7d", nil, nil)
	etag := week.header.Get("ETag")
	if etag == "" || week.header.Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("7d headers: %q", etag)
	}
	if again := ro.do("GET", path+"?range=7d", nil, map[string]string{"If-None-Match": etag}); again.status != 304 {
		t.Fatalf("7d revalidation: %d", again.status)
	}
	bad := ro.do("GET", path+"?range=2h", nil, nil)
	if bad.status != 400 || bad.code() != "invalid_argument" {
		t.Fatalf("invalid range: %d %s", bad.status, bad.raw)
	}
}
