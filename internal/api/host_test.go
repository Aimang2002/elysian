package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/auth"
	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/core"
)

// waitHostSample waits until the sampler has two samples (rates known).
func waitHostSample(t *testing.T, c *client) map[string]any {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		r := c.do("GET", "/host", nil, nil)
		if r.status != http.StatusOK {
			t.Fatalf("GET /host %d %s", r.status, r.raw)
		}
		if s, _ := r.body["sampler"].(map[string]any); s != nil && s["samples"].(float64) >= 2 {
			return r.body
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("no host samples")
	return nil
}

func TestHostEndpoints(t *testing.T) {
	e := newEnv(t, func(cfg *config.Config) {
		hostFixture(t, cfg, "owner")
		cfg.Host.Interval = core.Duration(time.Second)
	})
	admin := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	snap := waitHostSample(t, admin)
	caps, _ := snap["capabilities"].(map[string]any)
	if snap["supported"] != true || caps["battery"] != true || caps["ac"] != true || caps["gpu"] != true || snap["gpu_detected"] != true {
		t.Fatalf("owner fixture snapshot %s", mustJSON(snap))
	}
	gpus, _ := snap["gpus"].([]any)
	// No nvidia-smi (the helper points at a missing one): the NVIDIA card
	// is a driver_error, the Intel one has no metrics.
	states := map[string]string{}
	for _, g := range gpus {
		m := g.(map[string]any)
		states[m["id"].(string)] = m["state"].(string)
	}
	if states["nvidia0"] != "driver_error" || states["card1"] != "no_metrics" || len(states) != 2 {
		t.Fatalf("gpus %v", states)
	}

	ser := admin.do("GET", "/host/series?range=1h&metrics=mem,cpu", nil, nil)
	if ser.status != http.StatusOK || ser.body["interval"] != "1s" {
		t.Fatalf("series %d %s", ser.status, ser.raw)
	}
	// SPEC-0020: the series is compressed, the snapshot and the session
	// are not.
	for p, want := range map[string]string{"/host/series?range=1h&metrics=mem": "gzip", "/host": "", "/auth/me": ""} {
		if r := admin.do("GET", p, nil, map[string]string{"Accept-Encoding": "gzip"}); r.header.Get("Content-Encoding") != want {
			t.Errorf("%s: Content-Encoding %q", p, r.header.Get("Content-Encoding"))
		}
	}
	keys := map[string]bool{}
	for _, s := range ser.body["series"].([]any) {
		m := s.(map[string]any)
		keys[m["key"].(string)] = true
		if m["unit"] == "" || m["interval"] != "1s" {
			t.Fatalf("series without unit or interval: %v", m)
		}
	}
	// (The fixture does not move: CPU percentages stay "collecting".)
	if !keys["mem.available"] || keys["net.rx{enp2s0f1}"] {
		t.Fatalf("keys %v", keys)
	}
	if n := admin.do("GET", "/host/series?metrics=net", nil, nil); !strings.Contains(string(n.raw), `"net.rx{enp2s0f1}"`) || strings.Contains(string(n.raw), "mem.total") {
		t.Fatalf("net series %s", n.raw)
	}
	for _, bad := range []string{"/host/series?range=2h", "/host/series?metrics=cpu,bogus", "/host/top", "/host/top?by=disk", "/host/top?by=cpu&limit=0"} {
		if r := admin.do("GET", bad, nil, nil); r.status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", bad, r.status, r.raw)
		}
	}
	for _, r := range []string{"6h", "24h", "7d", "30d"} {
		if x := admin.do("GET", "/host/series?range="+r, nil, nil); x.status != http.StatusOK || x.body["range"] != r {
			t.Errorf("range %s: %d %s", r, x.status, x.raw)
		}
	}
	// The long ranges may be kept by the browser and checked again: a weak
	// ETag, and 304 without a body when it still matches (SPEC-0019 3.7).
	long := admin.do("GET", "/host/series?range=7d&metrics=cpu", nil, nil)
	etag := long.header.Get("ETag")
	if !strings.HasPrefix(etag, `W/"7d-`) || long.header.Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("7d headers: %q %q", etag, long.header.Get("Cache-Control"))
	}
	if again := admin.do("GET", "/host/series?range=7d&metrics=cpu", nil, map[string]string{"If-None-Match": etag}); again.status != http.StatusNotModified || len(again.raw) != 0 {
		t.Fatalf("revalidation: %d %q", again.status, again.raw)
	}
	if other := admin.do("GET", "/host/series?range=7d&metrics=mem", nil, map[string]string{"If-None-Match": etag}); other.status != http.StatusOK {
		t.Fatalf("another selection must not match: %d", other.status)
	}
	if short := admin.do("GET", "/host/series?range=1h", nil, nil); short.header.Get("ETag") != "" || short.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("short ranges stay uncached: %q %q", short.header.Get("ETag"), short.header.Get("Cache-Control"))
	}
	top := admin.do("GET", "/host/top?by=mem", nil, nil)
	if top.status != http.StatusOK || top.body["unit"] != "bytes" || top.body["total"] == nil {
		t.Fatalf("top %d %s", top.status, top.raw)
	}
	// The read template holds host:read; a token without it is refused, a
	// token holding it alone may read the host, not the units.
	reader := e.client(e.token(core.ScopeRead, core.TokenKindToken))
	if r := reader.do("GET", "/host", nil, nil); r.status != http.StatusOK {
		t.Fatalf("read template: %d %s", r.status, r.raw)
	}
	_, noHost, err := e.app.Auth.CreateToken(context.Background(), auth.TokenRequest{Name: "units-only",
		Statements: []core.Statement{{Permissions: []core.Permission{core.PermUnitsRead}, Resources: core.Resources{All: true}, Effect: core.EffectAllow}}})
	if err != nil {
		t.Fatal(err)
	}
	if r := e.client(noHost).do("GET", "/host", nil, nil); r.status != http.StatusForbidden || !strings.Contains(string(r.raw), "host:read") {
		t.Fatalf("units-only token: %d %s", r.status, r.raw)
	}
	_, secret, err := e.app.Auth.CreateToken(context.Background(), auth.TokenRequest{Name: "host-only",
		Statements: []core.Statement{{Permissions: []core.Permission{core.PermHostRead}, Resources: core.Resources{All: true}, Effect: core.EffectAllow}}})
	if err != nil {
		t.Fatal(err)
	}
	hostOnly := e.client(secret)
	if r := hostOnly.do("GET", "/host/series?range=1h", nil, nil); r.status != http.StatusOK {
		t.Fatalf("host:read token: %d %s", r.status, r.raw)
	}
	if r := hostOnly.do("GET", "/units", nil, nil); r.status != http.StatusForbidden {
		t.Fatalf("host:read is not units:read: %d", r.status)
	}
}

func TestHostSampleEvent(t *testing.T) {
	e := newEnv(t, func(cfg *config.Config) { cfg.Host.Interval = core.Duration(time.Second) })
	admin := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	asked, status := admin.openSSE(ctx, "/events/stream?type=host.sample", nil)
	all, _ := admin.openSSE(ctx, "/events/stream", nil)
	if status != 200 {
		t.Fatal(status)
	}
	deadline := time.After(10 * time.Second)
	for got := false; !got; {
		select {
		case ev := <-asked:
			if ev.typ != "host.sample" {
				continue
			}
			var data struct {
				ID   uint64 `json:"id"`
				Data struct {
					Values map[string]float64 `json:"values"`
				} `json:"data"`
			}
			if err := json.Unmarshal([]byte(ev.data), &data); err != nil {
				t.Fatal(err)
			}
			if ev.id != "" || data.ID != 0 || data.Data.Values["mem.total"] == 0 {
				t.Fatalf("host.sample %+v", ev)
			}
			got = true
		case <-deadline:
			t.Fatal("no host.sample on a stream that asked for it")
		}
	}
	// The stream that did not ask gets heartbeats and no samples.
	timeout := time.After(2500 * time.Millisecond)
	for done := false; !done; {
		select {
		case ev := <-all:
			if ev.typ == "host.sample" {
				t.Fatal("host.sample sent to a stream that did not ask for it")
			}
		case <-timeout:
			done = true
		}
	}
	// Never persisted.
	evs, err := e.app.State.ListEvents(context.Background(), core.EventQuery{Types: []core.EventType{core.EventHostSample}})
	if err != nil || len(evs) != 0 {
		t.Fatalf("persisted host samples: %d %v", len(evs), err)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
