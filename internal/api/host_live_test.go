package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/auth"
	"github.com/Aimang2002/operations/internal/config"
	"github.com/Aimang2002/operations/internal/core"
)

type hostSampleData struct {
	Time      string             `json:"time"`
	Values    map[string]float64 `json:"values"`
	Live      bool               `json:"live"`
	Interval  string             `json:"interval"`
	SampledAt map[string]string  `json:"sampled_at"`
}

// hostSamples collects the host.sample events of a stream for d.
func hostSamples(t *testing.T, ch <-chan sseEvent, d time.Duration) []hostSampleData {
	t.Helper()
	var out []hostSampleData
	timeout := time.After(d)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return out
			}
			if ev.typ != "host.sample" {
				continue
			}
			var e struct {
				ID   uint64         `json:"id"`
				Data hostSampleData `json:"data"`
			}
			if err := json.Unmarshal([]byte(ev.data), &e); err != nil || e.ID != 0 || ev.id != "" {
				t.Fatalf("host.sample %+v: %v", ev, err)
			}
			out = append(out, e.Data)
		case <-timeout:
			return out
		}
	}
}

// SPEC-0009: host_interval per connection, the live sampler in GET /host,
// limits and errors.
func TestHostLiveStream(t *testing.T) {
	e := newEnv(t, func(cfg *config.Config) { cfg.Host.Interval = core.Duration(time.Second) })
	admin := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	waitHostSample(t, admin)
	live := func() map[string]any {
		r := admin.do("GET", "/host", nil, nil)
		m, _ := r.body["live"].(map[string]any)
		if r.status != http.StatusOK || m == nil {
			t.Fatalf("GET /host %d %s", r.status, r.raw)
		}
		return m
	}
	if l := live(); l["running"] != false || l["subscribers"].(float64) != 0 {
		t.Fatalf("idle live sampler %v", l)
	}
	for _, bad := range []string{"abc", "0", "-1s", "100"} {
		if r := admin.do("GET", "/events/stream?type=host.sample&host_interval="+bad, nil, nil); r.status != http.StatusBadRequest ||
			!strings.Contains(string(r.raw), "host_interval") {
			t.Errorf("host_interval=%s: %d %s", bad, r.status, r.raw)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fast, st := admin.openSSE(ctx, "/events/stream?type=host.sample&host_interval=10ms", nil) // clamped to 100 ms
	slowCtx, slowCancel := context.WithCancel(ctx)
	slow, st2 := admin.openSSE(slowCtx, "/events/stream?type=host.sample&host_interval=500ms", nil)
	if st != 200 || st2 != 200 {
		t.Fatal(st, st2)
	}
	deadline := time.Now().Add(5 * time.Second)
	for l := live(); l["running"] != true || l["interval"] != "100ms" || l["subscribers"].(float64) != 2; l = live() {
		if time.Now().After(deadline) {
			t.Fatalf("live sampler %v", l)
		}
		time.Sleep(20 * time.Millisecond)
	}
	got := hostSamples(t, fast, 1500*time.Millisecond)
	if len(got) < 8 {
		t.Fatalf("%d samples in 1.5 s at 100 ms", len(got))
	}
	s := got[len(got)-1]
	if !s.Live || s.Interval != "100ms" || s.Values["mem.total"] == 0 || s.Values["disk.used{/}"] == 0 || s.SampledAt["disk"] == "" {
		t.Fatalf("live sample %+v", s)
	}
	slowGot := hostSamples(t, slow, 100*time.Millisecond) // what arrived meanwhile
	if len(slowGot) < 2 || len(slowGot) > 5 || slowGot[0].Interval != "500ms" {
		t.Fatalf("%d samples in about 1.6 s at 500 ms: %+v", len(slowGot), slowGot)
	}
	slowCancel()
	cancel()
	deadline = time.Now().Add(5 * time.Second)
	for l := live(); l["subscribers"].(float64) != 0; l = live() {
		if time.Now().After(deadline) {
			t.Fatalf("subscribers left %v", l)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Slower than recorded (1 s here): every n-th recorded sample, no live.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	every2, _ := admin.openSSE(ctx2, "/events/stream?type=host.sample&host_interval=2s", nil)
	plain, _ := admin.openSSE(ctx2, "/events/stream?type=host.sample", nil)
	a := hostSamples(t, every2, 4500*time.Millisecond)
	b := hostSamples(t, plain, 10*time.Millisecond)
	if len(a) < 2 || len(a) > 3 || len(b) < 4 || a[0].Live || b[0].Live {
		t.Fatalf("2 s: %d samples, plain: %d (live %v)", len(a), len(b), len(a) > 0 && a[0].Live)
	}
	cancel2()

	// host.sample needs host:read.
	_, unitsOnly, err := e.app.Auth.CreateToken(context.Background(), auth.TokenRequest{Name: "units-only",
		Statements: []core.Statement{{Permissions: []core.Permission{core.PermUnitsRead}, Resources: core.Resources{All: true}, Effect: core.EffectAllow}}})
	if err != nil {
		t.Fatal(err)
	}
	if r := e.client(unitsOnly).do("GET", "/events/stream?type=host.sample&host_interval=100ms", nil, nil); r.status != http.StatusForbidden ||
		!strings.Contains(string(r.raw), "host:read") {
		t.Fatalf("units-only token: %d %s", r.status, r.raw)
	}
	reader := e.client(e.token(core.ScopeRead, core.TokenKindToken))
	ctx3, cancel3 := context.WithCancel(context.Background())
	defer cancel3()
	if _, st := reader.openSSE(ctx3, "/events/stream?type=host.sample&host_interval=250ms", nil); st != 200 {
		t.Fatalf("read template: %d", st)
	}
}
