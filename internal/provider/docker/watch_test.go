package docker

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/provider/docker/dockertest"
)

type recorder struct {
	mu  sync.Mutex
	log []string // "hook:x" or "obs:<container>:<phase>:<reason>"
	obs []core.Observation
}

func (r *recorder) add(s string) {
	r.mu.Lock()
	r.log = append(r.log, s)
	r.mu.Unlock()
}

func (r *recorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.log...)
}

// watch runs Watch with a hook and records hooks and observations in order.
func watch(t *testing.T, p *Provider, hook func(string)) (*recorder, context.CancelFunc) {
	t.Helper()
	r := &recorder{}
	p.hook = func(point string) {
		r.add("hook:" + point)
		if hook != nil {
			hook(point)
		}
	}
	sink := make(chan core.Observation, 64)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = p.Watch(ctx, sink)
	}()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case o := <-sink:
				r.mu.Lock()
				r.obs = append(r.obs, o)
				r.log = append(r.log, "obs:"+o.ID.Name+":"+string(o.Phase)+":"+o.ReasonCode)
				r.mu.Unlock()
			}
		}
	}()
	t.Cleanup(func() { cancel(); <-done })
	return r, cancel
}

func waitFor(t *testing.T, r *recorder, what string, cond func([]string) bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond(r.snapshot()) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s; log %v", what, r.snapshot())
}

func contains(s string) func([]string) bool {
	return func(log []string) bool {
		for _, l := range log {
			if l == s {
				return true
			}
		}
		return false
	}
}

func index(log []string, s string) int {
	for i, l := range log {
		if l == s {
			return i
		}
	}
	return -1
}

// TestWatchSubscribesBeforeTheFullResync drives the interleavings through
// the hooks: a change right after subscribing and one right after the
// full resync must both arrive, and the resync must come after the
// subscription (otherwise a change between the two would be lost).
func TestWatchSubscribesBeforeTheFullResync(t *testing.T) {
	d, p := setup(t)
	d.Add(dockertest.Container{Name: "a", Status: "running", RestartPolicy: "unless-stopped"})
	d.Add(dockertest.Container{Name: "b", Status: "running", RestartPolicy: "unless-stopped"})
	ctx := context.Background()
	p.Observe(ctx, ref("a", "a"))
	p.Observe(ctx, ref("b", "b"))
	once := map[string]bool{}
	r, _ := watch(t, p, func(point string) {
		if once[point] {
			return
		}
		once[point] = true
		switch point {
		case "subscribed":
			_ = d.Exit("a", 3, false) // before the resync reads it
		case "resynced":
			_ = d.SetPolicy("b", "no") // after the resync read it: only the event tells
		}
	})
	waitFor(t, r, "a failed and b's policy change", func(log []string) bool {
		return contains("obs:a:failed:")(log) && boolPolicy(r, "b") == "no"
	})
	log := r.snapshot()
	sub, res := index(log, "hook:subscribed"), index(log, "hook:resynced")
	if sub < 0 || res < 0 || sub > res {
		t.Fatalf("order %v", log)
	}
	for i := 0; i < sub; i++ {
		if strings.HasPrefix(log[i], "obs:") {
			t.Fatalf("observation sent before subscribing: %v", log)
		}
	}
}

func boolPolicy(r *recorder, name string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	v := ""
	for _, o := range r.obs {
		if o.ID.Name == name && o.BootSetting != nil {
			v = o.BootSetting.Value
		}
	}
	return v
}

func TestWatchReconnectsAndSurvivesTheDaemonGoingAway(t *testing.T) {
	d, p := setup(t)
	d.Add(dockertest.Container{Name: "a", Status: "running"})
	p.Observe(context.Background(), ref("a", "a"))
	r, _ := watch(t, p, nil)
	waitFor(t, r, "first resync", contains("hook:resynced"))

	// The event stream drops: units are briefly unknown, then resynced.
	d.DropEvents()
	waitFor(t, r, "unknown while disconnected", contains("obs:a:unknown:docker_unavailable"))
	waitFor(t, r, "second resync", func(log []string) bool {
		n := 0
		for _, l := range log {
			if l == "hook:resynced" {
				n++
			}
		}
		return n >= 2
	})

	// The daemon disappears entirely, then comes back.
	d.Close()
	before := len(r.snapshot())
	waitFor(t, r, "unavailable", func(log []string) bool {
		return index(log[before:], "obs:a:unknown:docker_unavailable") >= 0
	})
	_ = d.Exit("a", 0, false) // changed while the panel could not see it
	if err := d.Listen(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, r, "recovered with the current state", contains("obs:a:exited:"))
}

// TestSecretsNeverLeaveTheProvider: the fake secret in the environment,
// command line and mount source never appears in observations, events
// passed on, logs, stats or preflight results.
func TestSecretsNeverLeaveTheProvider(t *testing.T) {
	d, p := setup(t)
	dockertest.Seed(d)
	ctx := context.Background()
	var out []any
	for _, n := range d.Names() {
		o, _ := p.Observe(ctx, ref(n, n))
		out = append(out, o)
		if s, err := p.Stats(ctx, ref(n, n)); err == nil {
			out = append(out, s)
		}
		if ls, err := p.Logs(ctx, ref(n, n), core.LogQuery{Tail: 10}); err == nil {
			for {
				l, err := ls.Next(ctx)
				if err != nil {
					break
				}
				out = append(out, l)
			}
			ls.Close()
		}
		out = append(out, p.Preflight(ctx, ref(n, n).Spec))
	}
	disc, err := p.Discover(ctx)
	if err != nil || len(disc) != len(d.Names()) {
		t.Fatalf("discover %d of %d: %v", len(disc), len(d.Names()), err)
	}
	out = append(out, disc)
	r, _ := watch(t, p, nil)
	waitFor(t, r, "resync", contains("hook:resynced"))
	_ = d.SetHealth("demo-docker-health", "unhealthy")
	waitFor(t, r, "event-driven observation", func([]string) bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, o := range r.obs {
			if o.ID.Name == "demo-docker-health" && o.ProviderHealth == core.HealthUnhealthy {
				return true
			}
		}
		return false
	})
	r.mu.Lock()
	for _, o := range r.obs {
		out = append(out, o, o.Unavailable, string(o.ProviderHealth))
	}
	r.mu.Unlock()
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), dockertest.Secret) || strings.Contains(string(b), "OPS_FAKE_SECRET") {
		t.Fatal("the fake secret leaked out of the provider")
	}
	if !strings.Contains(string(b), "demo-docker-web") {
		t.Fatal("nothing was collected")
	}
}

// TestDiscover: every container (exited ones too) with the panel's
// attribute whitelist, enabled derived from the restart policy and the
// lower-case name; only reads reach the daemon. The watcher connects
// without units and signals DiscoveryChanges on events and outages.
func TestDiscover(t *testing.T) {
	d, p := setup(t)
	dockertest.Seed(d)
	ctx := context.Background()
	before := len(d.Requests())
	got, err := p.Discover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]core.Discovered{}
	for _, x := range got {
		by[x.Name] = x
	}
	cache, backup := by["inbox-cache"], by["Inbox-Backup"]
	if cache.Phase != core.PhaseRunning || cache.Suggested["enabled"] != true || cache.SuggestedName != "inbox-cache" ||
		cache.Attributes["image"] != "redis:7-alpine" || cache.Attributes["restart_policy"] != "unless-stopped" ||
		cache.Attributes["ports"] != "0.0.0.0:16379→6379/tcp" || cache.Attributes["state"] != "running" || cache.Ref["container"] != "inbox-cache" {
		t.Fatalf("inbox-cache %+v", cache)
	}
	if backup.Phase != core.PhaseExited || backup.Suggested["enabled"] != false || backup.SuggestedName != "inbox-backup" ||
		backup.Attributes["restart_policy"] != "no" || backup.Attributes["state"] != "exited" {
		t.Fatalf("Inbox-Backup %+v", backup)
	}
	if sec, ok := cache.Suggested["docker"].(map[string]any); !ok || sec["container"] != "inbox-cache" {
		t.Fatalf("suggested %+v", cache.Suggested)
	}
	for k := range cache.Attributes {
		switch k {
		case "image", "state", "ports", "restart_policy", "log_driver", "container_id":
		default:
			t.Fatalf("attribute %q outside the whitelist", k)
		}
	}
	for _, r := range d.Requests()[before:] {
		if !strings.HasPrefix(r, "GET ") {
			t.Fatalf("discovery sent %s", r)
		}
	}

	// No unit at all: the watcher still connects and reports changes.
	r, cancel := watch(t, p, nil)
	defer cancel()
	waitFor(t, r, "subscribed without units", contains("hook:subscribed"))
	drain := func() {
		for {
			select {
			case <-p.DiscoveryChanges():
			default:
				return
			}
		}
	}
	signalled := func(what string) {
		t.Helper()
		select {
		case <-p.DiscoveryChanges():
		case <-time.After(5 * time.Second):
			t.Fatalf("no discovery signal after %s", what)
		}
	}
	drain()
	d.Create(dockertest.Container{Name: "fresh", Image: "fake/new:1", Status: "running"})
	signalled("create")
	drain()
	if err := d.Rename("fresh", "fresh2"); err != nil {
		t.Fatal(err)
	}
	signalled("rename")
	drain()
	d.Close()
	signalled("daemon gone")
	_, err = p.Discover(ctx)
	var re *core.ReasonError
	if !errors.As(err, &re) || re.Code != core.ReasonDockerUnavailable || re.Params["cause"] != "socket_missing" {
		t.Fatalf("discover while down: %v", err)
	}
}
