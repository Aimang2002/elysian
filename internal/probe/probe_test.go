package probe

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

func hs(typ string, cfg map[string]any) core.HealthSpec {
	return core.HealthSpec{Type: typ, Config: cfg}
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs("../../testdata/fixtures/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func runCheck(t *testing.T, f core.ProbeFactory, h core.HealthSpec, timeout time.Duration) core.ProbeResult {
	t.Helper()
	p, err := f.New(h)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return p.Check(ctx)
}

func TestValidation(t *testing.T) {
	r := NewRegistry(core.SystemClock{})
	cases := []struct {
		typ   string
		cfg   map[string]any
		field string
	}{
		{"tcp", map[string]any{}, "port"},
		{"tcp", map[string]any{"port": 70000}, "port"},
		{"tcp", map[string]any{"port": 80, "prot": 1}, "prot"},
		{"http", map[string]any{"url": "ftp://x"}, "url"},
		{"http", map[string]any{"url": "http://x", "expect_status": []any{"ok"}}, "expect_status.0"},
		{"cmd", map[string]any{}, "command"},
		{"cmd", map[string]any{"command": []any{"x"}, "cwd": "rel"}, "cwd"},
	}
	for _, c := range cases {
		f, _ := r.Lookup(c.typ)
		err := f.Validate(hs(c.typ, c.cfg))
		if err == nil || !strings.Contains(err.Error(), c.field+":") {
			t.Errorf("%s %v: want error on %s, got %v", c.typ, c.cfg, c.field, err)
		}
	}
	for typ, cfg := range map[string]map[string]any{
		"tcp":  {"port": 80, "host": "localhost"},
		"http": {"url": "http://127.0.0.1:1/", "expect_status": []any{200, 204}, "body_contains": "ok"},
		"cmd":  {"command": []any{"/bin/true"}, "cwd": "/"},
	} {
		f, _ := r.Lookup(typ)
		if err := f.Validate(hs(typ, cfg)); err != nil {
			t.Errorf("%s: %v", typ, err)
		}
	}
}

func TestTCP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	f := TCP{clock: core.SystemClock{}}
	if r := runCheck(t, f, hs("tcp", map[string]any{"port": port}), time.Second); !r.OK {
		t.Fatalf("open port: %+v", r)
	}
	_ = ln.Close()
	if r := runCheck(t, f, hs("tcp", map[string]any{"port": port}), time.Second); r.OK || r.Message == "" {
		t.Fatalf("closed port: %+v", r)
	}
}

func TestHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte("all ok"))
		case "/redirect":
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	f := HTTP{clock: core.SystemClock{}}
	cases := []struct {
		cfg map[string]any
		ok  bool
	}{
		{map[string]any{"url": srv.URL + "/ok"}, true},
		{map[string]any{"url": srv.URL + "/ok", "body_contains": "ok"}, true},
		{map[string]any{"url": srv.URL + "/ok", "body_contains": "nope"}, false},
		{map[string]any{"url": srv.URL + "/fail"}, false},
		{map[string]any{"url": srv.URL + "/fail", "expect_status": []any{500}}, true},
		{map[string]any{"url": srv.URL + "/redirect"}, true},
		{map[string]any{"url": srv.URL + "/redirect", "expect_status": []any{200}}, false},
	}
	for _, c := range cases {
		if r := runCheck(t, f, hs("http", c.cfg), 2*time.Second); r.OK != c.ok {
			t.Errorf("%v: got %+v, want ok=%v", c.cfg, r, c.ok)
		}
	}
}

func TestCmd(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ready")
	f := Cmd{clock: core.SystemClock{}}
	h := hs("cmd", map[string]any{"command": []any{fixture(t, "check-file.sh"), marker}})
	if r := runCheck(t, f, h, 2*time.Second); r.OK {
		t.Fatal("check passed without the marker file")
	}
	_ = os.WriteFile(marker, nil, 0o644)
	if r := runCheck(t, f, h, 2*time.Second); !r.OK {
		t.Fatalf("check failed with the marker file: %+v", r)
	}
}

func TestCmdTimeoutKillsTheCheck(t *testing.T) {
	f := Cmd{clock: core.SystemClock{}}
	h := hs("cmd", map[string]any{"command": []any{"/bin/sh", fixture(t, "service.sh")}})
	start := time.Now()
	r := runCheck(t, f, h, 300*time.Millisecond)
	if r.OK || !strings.Contains(r.Message, "timed out") {
		t.Fatalf("result %+v", r)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("timeout not enforced")
	}
}

type sink struct {
	mu      sync.Mutex
	changes []core.Health
}

func (s *sink) SetHealth(_ core.UnitID, h core.Health, _ string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.changes = append(s.changes, h)
}

func (s *sink) last() core.Health {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.changes) == 0 {
		return ""
	}
	return s.changes[len(s.changes)-1]
}

func waitHealth(t *testing.T, s *sink, want core.Health) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if s.last() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("health %q not reached, changes %v", want, s.changes)
}

func TestSchedulerThresholdAndPhase(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ready")
	_ = os.WriteFile(marker, nil, 0o644)
	var running atomic.Bool
	running.Store(true)
	s := &sink{}
	var instance atomic.Int32
	sched := NewScheduler(NewRegistry(core.SystemClock{}), s, func(core.UnitID) InstanceState {
		if running.Load() {
			return InstanceState{Phase: core.PhaseRunning, Instance: fmt.Sprint(instance.Load())}
		}
		return InstanceState{Phase: core.PhaseStopped}
	}, nil, nil)
	defer sched.Close()
	id := core.UnitID{Node: "local", Provider: "process", Name: "x"}
	h := core.HealthSpec{Type: "cmd", Interval: core.Duration(50 * time.Millisecond), Failures: 3,
		Config: map[string]any{"command": []any{fixture(t, "check-file.sh"), marker}}}
	sched.Set(id, &h)
	waitHealth(t, s, core.HealthHealthy)

	_ = os.Remove(marker)
	waitHealth(t, s, core.HealthUnhealthy)
	s.mu.Lock()
	n := len(s.changes)
	s.mu.Unlock()
	if n != 2 {
		t.Fatalf("expected healthy then unhealthy without flapping, got %v", s.changes)
	}

	// A new instance (restart) starts over from unknown.
	instance.Add(1)
	waitHealth(t, s, core.HealthUnknown)
	waitHealth(t, s, core.HealthUnhealthy)

	running.Store(false)
	waitHealth(t, s, core.HealthUnknown)
	running.Store(true)
	_ = os.WriteFile(marker, nil, 0o644)
	waitHealth(t, s, core.HealthHealthy)

	// Setting the same spec again keeps the loop; removing it stops it.
	sched.Set(id, &h)
	sched.Set(id, nil)
	sched.mu.Lock()
	left := len(sched.checks)
	sched.mu.Unlock()
	if left != 0 {
		t.Fatal("check not removed")
	}
}

func TestSchedulerStartPeriod(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ready")
	s := &sink{}
	var instance atomic.Int32
	started := time.Now()
	sched := NewScheduler(NewRegistry(core.SystemClock{}), s, func(core.UnitID) InstanceState {
		return InstanceState{Phase: core.PhaseRunning, Instance: fmt.Sprint(instance.Load()), StartedAt: started}
	}, nil, nil)
	defer sched.Close()
	id := core.UnitID{Node: "local", Provider: "process", Name: "slow"}
	h := core.HealthSpec{Type: "cmd", Interval: core.Duration(50 * time.Millisecond), Failures: 1, StartPeriod: core.Duration(800 * time.Millisecond),
		Config: map[string]any{"command": []any{fixture(t, "check-file.sh"), marker}}}
	sched.Set(id, &h)
	waitHealth(t, s, core.HealthStarting)
	time.Sleep(300 * time.Millisecond)
	if s.last() != core.HealthStarting {
		t.Fatalf("left the grace period early: %v", s.changes)
	}
	// After the grace period, failures count: unhealthy.
	waitHealth(t, s, core.HealthUnhealthy)
	if time.Since(started) < 800*time.Millisecond {
		t.Fatal("judged unhealthy inside start_period")
	}
	// A new instance gets a new grace period; success ends it early.
	started = time.Now()
	instance.Add(1)
	waitHealth(t, s, core.HealthStarting)
	_ = os.WriteFile(marker, nil, 0o644)
	waitHealth(t, s, core.HealthHealthy)
}
