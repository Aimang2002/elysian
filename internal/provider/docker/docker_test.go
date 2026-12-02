package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/provider/docker/dockertest"
)

func ref(name, container string) core.Ref {
	id := core.UnitID{Node: "local", Provider: Kind, Name: name}
	return core.Ref{ID: id, Spec: core.RawSpec{ID: id, Config: map[string]any{"docker": map[string]any{"container": container}}}}
}

func setup(t *testing.T) (*dockertest.Server, *Provider) {
	t.Helper()
	d := dockertest.Start(t)
	return d, New(Options{Socket: d.Socket(), Timeout: 2 * time.Second})
}

func TestStateMapping(t *testing.T) {
	d, p := setup(t)
	now := time.Now()
	zero := func(c dockertest.Container) dockertest.Container {
		c.Env = []string{"OPS_FAKE_SECRET=" + dockertest.Secret}
		return c
	}
	d.Add(zero(dockertest.Container{Name: "c-created", Status: "created"}))
	d.Add(zero(dockertest.Container{Name: "c-running", Status: "running", RestartPolicy: "unless-stopped", Pid: 4242, StartedAt: now.Add(-time.Minute),
		Ports: map[string]string{"80/tcp": "8080"}, Image: "nginx:alpine"}))
	d.Add(zero(dockertest.Container{Name: "c-restarting", Status: "restarting", RestartCount: 5, ExitCode: 1, RestartPolicy: "always"}))
	d.Add(zero(dockertest.Container{Name: "c-removing", Status: "removing"}))
	d.Add(zero(dockertest.Container{Name: "c-exit0", Status: "exited", ExitCode: 0}))
	d.Add(zero(dockertest.Container{Name: "c-exit1", Status: "exited", ExitCode: 1}))
	d.Add(zero(dockertest.Container{Name: "c-oom", Status: "exited", ExitCode: 137, OOMKilled: true}))
	d.Add(zero(dockertest.Container{Name: "c-dead", Status: "dead", ExitCode: 255}))
	d.Add(zero(dockertest.Container{Name: "c-paused", Status: "paused"}))
	d.Add(zero(dockertest.Container{Name: "c-health", Status: "running", Health: "starting"}))
	d.Add(zero(dockertest.Container{Name: "c-nolog", Status: "running", LogDriver: "syslog"}))
	ctx := context.Background()
	cases := []struct {
		container string
		phase     core.Phase
		reason    string
		check     func(o core.Observation) string
	}{
		{"c-created", core.PhaseStopped, "", nil},
		{"c-running", core.PhaseRunning, "", func(o core.Observation) string {
			if o.PID != 4242 || o.StartedAt.IsZero() || o.BootSetting == nil || !o.BootSetting.Enabled || o.BootSetting.Value != "unless-stopped" ||
				o.Attributes["ports"] != "0.0.0.0:8080→80/tcp" || o.Attributes["image"] != "nginx:alpine" || len(o.Attributes["container_id"]) != 12 {
				return "running details"
			}
			return ""
		}},
		{"c-restarting", core.PhaseBackoff, "", func(o core.Observation) string {
			if o.Restarts != 5 {
				return "restart count"
			}
			return ""
		}},
		{"c-removing", core.PhaseStopping, "", nil},
		{"c-exit0", core.PhaseExited, "", func(o core.Observation) string {
			if o.Completed || o.RunsToCompletion || o.Exit == nil || *o.Exit.Code != 0 || o.BootSetting.Enabled || o.BootSetting.OnValue != "unless-stopped" {
				return "exit 0"
			}
			return ""
		}},
		{"c-exit1", core.PhaseFailed, "", func(o core.Observation) string {
			if o.Exit == nil || *o.Exit.Code != 1 {
				return "exit code"
			}
			return ""
		}},
		{"c-oom", core.PhaseFailed, core.ReasonOOMKilled, nil},
		{"c-dead", core.PhaseFailed, "", nil},
		{"c-paused", core.PhaseUnknown, core.ReasonContainerPaused, func(o core.Observation) string {
			if len(o.Unavailable) != 1 || o.Unavailable[0] != core.CapStart {
				return "paused: only start withheld"
			}
			return ""
		}},
		{"c-missing", core.PhaseUnknown, core.ReasonContainerMissing, func(o core.Observation) string {
			if o.ReasonParams["container"] != "c-missing" || !has(o.Unavailable, core.CapStart, core.CapStop, core.CapRestart) {
				return "missing: start/stop/restart withheld"
			}
			return ""
		}},
		{"c-health", core.PhaseRunning, "", func(o core.Observation) string {
			if o.ProviderHealth != core.HealthStarting {
				return "container health"
			}
			return ""
		}},
		{"c-nolog", core.PhaseRunning, "", func(o core.Observation) string {
			if !has(o.Unavailable, core.CapLogs) || len(o.CapabilityNotes) != 1 || o.CapabilityNotes[0].Params["driver"] != "syslog" {
				return "unreadable log driver"
			}
			return ""
		}},
	}
	for _, c := range cases {
		o, err := p.Observe(ctx, ref("u-"+c.container, c.container))
		if err != nil {
			t.Fatalf("%s: %v", c.container, err)
		}
		if o.Phase != c.phase || o.ReasonCode != c.reason {
			t.Errorf("%s: phase %s reason %q, want %s %q", c.container, o.Phase, o.ReasonCode, c.phase, c.reason)
		}
		if c.check != nil {
			if msg := c.check(o); msg != "" {
				t.Errorf("%s: %s: %+v", c.container, msg, o)
			}
		}
	}
	// Daemon gone: unknown with docker_unavailable, not an error.
	d.Close()
	o, err := p.Observe(ctx, ref("u-running", "c-running"))
	if err != nil || o.Phase != core.PhaseUnknown || o.ReasonCode != core.ReasonDockerUnavailable || o.ReasonParams["detail"] == "" ||
		o.ReasonParams["cause"] != "socket_missing" || !o.ProviderUnavailable {
		t.Fatalf("daemon gone: %+v %v", o, err)
	}
}

func has(list []core.Capability, want ...core.Capability) bool {
	for _, w := range want {
		found := false
		for _, c := range list {
			if c == w {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func TestVersionOutsideRange(t *testing.T) {
	d, p := setup(t)
	d.Add(dockertest.Container{Name: "web", Status: "running"})
	d.SetVersion("1.60", "1.50")
	o, _ := p.Observe(context.Background(), ref("web", "web"))
	if o.ReasonCode != core.ReasonDockerUnavailable || !strings.Contains(o.ReasonParams["detail"], "1.44") || o.ReasonParams["cause"] != "api_version_unsupported" {
		t.Fatalf("version range excluding 1.44: %+v", o)
	}
	if err := p.Start(context.Background(), ref("web", "web"), core.StartOptions{}); !core.IsCode(err, core.CodeProviderUnavailable) {
		t.Fatalf("start with an unsupported daemon: %v", err)
	}
	for _, r := range d.Requests() {
		if strings.Contains(r, "/containers/") {
			t.Fatalf("container endpoint called despite the version mismatch: %s", r)
		}
	}
}

func TestControlIsIdempotent(t *testing.T) {
	d, p := setup(t)
	d.Add(dockertest.Container{Name: "app", Status: "exited", RestartPolicy: "unless-stopped"})
	ctx := context.Background()
	r := ref("app", "app")
	for i := 0; i < 2; i++ {
		if err := p.Start(ctx, r, core.StartOptions{}); err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
	}
	if c, _ := d.Get("app"); c.Status != "running" {
		t.Fatalf("not running: %s", c.Status)
	}
	if err := p.Restart(ctx, r); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := p.Stop(ctx, r, core.StopOptions{Timeout: 3 * time.Second}); err != nil {
			t.Fatalf("stop %d: %v", i, err)
		}
	}
	if c, _ := d.Get("app"); c.Status != "exited" || c.RestartPolicy != "unless-stopped" {
		t.Fatalf("after stop: %+v", c)
	}
	if err := p.Start(ctx, ref("gone", "gone"), core.StartOptions{}); !core.IsCode(err, core.CodeNotFound) {
		t.Fatalf("start a missing container: %v", err)
	}
	stops := 0
	for _, rq := range d.Requests() {
		if strings.HasSuffix(rq, "/stop") {
			stops++
		}
	}
	if stops != 2 {
		t.Fatalf("stop requests %d", stops)
	}
}

func TestSetBootMapsRestartPolicy(t *testing.T) {
	d, p := setup(t)
	d.Add(dockertest.Container{Name: "a", Status: "running", RestartPolicy: "no"})
	d.Add(dockertest.Container{Name: "b", Status: "running", RestartPolicy: "on-failure", MaxRetry: 3})
	ctx := context.Background()
	if err := p.SetBoot(ctx, ref("a", "a"), true); err != nil {
		t.Fatal(err)
	}
	if c, _ := d.Get("a"); c.RestartPolicy != "unless-stopped" {
		t.Fatalf("on from no: %s", c.RestartPolicy)
	}
	before := len(d.Requests())
	if err := p.SetBoot(ctx, ref("b", "b"), true); err != nil {
		t.Fatal(err)
	}
	if c, _ := d.Get("b"); c.RestartPolicy != "on-failure" || c.MaxRetry != 3 {
		t.Fatalf("a policy that already starts at boot was changed: %+v", c)
	}
	for _, r := range d.Requests()[before:] {
		if strings.HasSuffix(r, "/update") {
			t.Fatal("no-op SetBoot sent an update")
		}
	}
	if err := p.SetBoot(ctx, ref("b", "b"), false); err != nil {
		t.Fatal(err)
	}
	if c, _ := d.Get("b"); c.RestartPolicy != "no" {
		t.Fatalf("off: %s", c.RestartPolicy)
	}
}

func TestFakeRefusesEverythingOutsideTheAllowlist(t *testing.T) {
	d, err := dockertest.New(t.TempDir() + "/d.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.Add(dockertest.Container{Name: "x", Status: "running"})
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var dd net.Dialer
		return dd.DialContext(ctx, "unix", d.Socket())
	}}}
	forbidden := []string{
		"POST /v1.44/containers/create", "DELETE /v1.44/containers/x", "POST /v1.44/containers/x/exec",
		"POST /v1.44/images/create", "GET /v1.44/networks", "GET /v1.44/volumes", "POST /v1.44/containers/x/kill",
		"POST /v1.44/containers/x/pause", "GET /v1.43/containers/json", "POST /v1.44/containers/x/attach",
	}
	for _, f := range forbidden {
		m, path, _ := strings.Cut(f, " ")
		req, _ := http.NewRequest(m, "http://docker"+path, nil)
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: status %d", f, resp.StatusCode)
		}
	}
	// update may only touch the restart policy
	req, _ := http.NewRequest("POST", "http://docker/v1.44/containers/x/update", strings.NewReader(`{"Memory": 1}`))
	if resp, err := hc.Do(req); err == nil {
		resp.Body.Close()
	}
	if got := len(d.Violations()); got != len(forbidden)+1 {
		t.Fatalf("violations %d: %v", got, d.Violations())
	}
}

func readAll(t *testing.T, s core.LogStream, n int) []string {
	t.Helper()
	var out []string
	for len(out) < n {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		l, err := s.Next(ctx)
		cancel()
		if err != nil {
			t.Fatalf("after %v: %v", out, err)
		}
		out = append(out, l.Text)
	}
	return out
}

func TestLogsBothStreamFormats(t *testing.T) {
	d, p := setup(t)
	base := time.Now().Add(-time.Minute)
	for _, c := range []dockertest.Container{{Name: "plain", Status: "running"}, {Name: "tty", Status: "running", Tty: true}} {
		d.Add(c)
		for i, txt := range []string{"one", "two", "three"} {
			d.LogAt(c.Name, base.Add(time.Duration(i)*time.Second), c.Name+" "+txt)
		}
		s, err := p.Logs(context.Background(), ref(c.Name, c.Name), core.LogQuery{Tail: 2})
		if err != nil {
			t.Fatal(err)
		}
		got := readAll(t, s, 2)
		if got[0] != c.Name+" two" || got[1] != c.Name+" three" {
			t.Fatalf("%s tail: %v", c.Name, got)
		}
		if _, err := s.Next(context.Background()); !errors.Is(err, io.EOF) {
			t.Fatalf("%s: non-follow stream should end: %v", c.Name, err)
		}
		s.Close()
	}
	d.Add(dockertest.Container{Name: "none", Status: "running", LogDriver: "none"})
	if _, err := p.Logs(context.Background(), ref("none", "none"), core.LogQuery{Tail: 5}); !core.IsCode(err, core.CodeUnsupported) {
		t.Fatalf("unreadable driver: %v", err)
	}
}

// TestLogFollowResumesWithoutDuplicates cuts the follow stream at a
// chosen point (through the reconnect hook, not timing) right after lines
// that share one timestamp, and checks nothing repeats and nothing is
// lost.
func TestLogFollowResumesWithoutDuplicates(t *testing.T) {
	d, p := setup(t)
	d.Add(dockertest.Container{Name: "app", Status: "running"})
	t0 := time.Now().Add(-time.Second).Truncate(time.Millisecond)
	d.LogAt("app", t0, "a")
	d.LogAt("app", t0.Add(time.Millisecond), "b1")
	d.LogAt("app", t0.Add(time.Millisecond), "b2") // same timestamp as b1
	var reconnects int
	var mu sync.Mutex
	p.hook = func(point string) {
		if point != "logs-reconnect" {
			return
		}
		mu.Lock()
		reconnects++
		mu.Unlock()
		// While disconnected, more lines arrive: one at the very same
		// timestamp as the last delivered line, and a later one.
		d.LogAt("app", t0.Add(time.Millisecond), "b3")
		d.LogAt("app", t0.Add(2*time.Millisecond), "c")
	}
	s, err := p.Logs(context.Background(), ref("app", "app"), core.LogQuery{Tail: 10, Follow: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	first := readAll(t, s, 3)
	d.CutLogs()
	rest := readAll(t, s, 2)
	got := strings.Join(append(first, rest...), ",")
	if got != "a,b1,b2,b3,c" {
		t.Fatalf("lines %s", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if reconnects != 1 {
		t.Fatalf("reconnects %d", reconnects)
	}
}

func TestStatsUsesDockerFormula(t *testing.T) {
	d, p := setup(t)
	d.Add(dockertest.Container{Name: "app", Status: "running"})
	ctx := context.Background()
	first, err := p.Stats(ctx, ref("app", "app"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := p.Stats(ctx, ref("app", "app"))
	if err != nil {
		t.Fatal(err)
	}
	if first.CPUPercent != 0 || second.CPUPercent < 19.9 || second.CPUPercent > 20.1 || second.RSSBytes != 120<<20 || second.Processes != 7 {
		t.Fatalf("stats %+v %+v", first, second)
	}
}

func TestValidateNeverTouchesDocker(t *testing.T) {
	p := New(Options{Socket: "/nonexistent/docker.sock"})
	cases := map[string]string{
		`{"docker":{"container":"napcat"}}`:   "",
		`{"docker":{"container":"bad name"}}`: "docker.container",
		`{"docker":{}}`:                       "docker.container",
		`{}`:                                  "docker",
		`{"docker":{"container":"x","contaner":1}}`: "docker.contaner",
		`{"docker":{"container":"x"},"dokcer":{}}`:  "dokcer",
	}
	for doc, field := range cases {
		var cfg map[string]any
		_ = json.Unmarshal([]byte(doc), &cfg)
		err := p.Validate(core.RawSpec{Config: cfg})
		if field == "" {
			if err != nil {
				t.Errorf("%s: %v", doc, err)
			}
			continue
		}
		var ve *core.ValidationError
		if !errors.As(err, &ve) || ve.Fields[0].Field != field {
			t.Errorf("%s: %v, want field %s", doc, err, field)
		}
	}
}

func TestPreflightWarnsAboutMissingContainer(t *testing.T) {
	d, p := setup(t)
	d.Add(dockertest.Container{Name: "here", Status: "running"})
	if w := p.Preflight(context.Background(), ref("x", "here").Spec); len(w) != 0 {
		t.Fatalf("existing container: %+v", w)
	}
	w := p.Preflight(context.Background(), ref("x", "gone").Spec)
	if len(w) != 1 || w[0].Code != "container_missing" {
		t.Fatalf("missing container: %+v", w)
	}
}

// TestRealSocketIsForbiddenInTests: a test that forgot to point the
// provider at a fake daemon fails before it reaches the real one.
func TestRealSocketIsForbiddenInTests(t *testing.T) {
	p := New(Options{})
	defer func() {
		r := recover()
		if r == nil || !strings.Contains(fmt.Sprint(r), DefaultSocket) {
			t.Fatalf("dialling %s in a test did not fail: %v", DefaultSocket, r)
		}
	}()
	_, _ = p.Discover(context.Background())
}

// TestOwnsProcess: a process whose cgroup names the running container
// belongs to its unit, with either cgroup driver (SPEC-0008, GPU memory by
// service).
func TestOwnsProcess(t *testing.T) {
	d, p := setup(t)
	id := strings.Repeat("ab12", 16)
	d.Add(dockertest.Container{ID: id, Name: "sovits", Status: "running", Pid: 4242})
	d.Add(dockertest.Container{Name: "stopped", Status: "exited"})
	ctx := context.Background()
	var owner core.ProcessOwner = p
	r := ref("sovits", "sovits")
	cases := []struct {
		cgroup string
		want   bool
	}{
		{"/system.slice/docker-" + id + ".scope", true},
		{"/docker/" + id, true},
		{"/docker/" + id + "/child", true},
		{"/system.slice/docker-" + id[:12] + ".scope", false},
		{"/system.slice/containerd.service", false},
		{"", false},
	}
	for _, c := range cases {
		if got := owner.OwnsProcess(ctx, r, core.ProcessInfo{PID: 5000, Cgroup: c.cgroup}); got != c.want {
			t.Errorf("cgroup %q: %v, want %v", c.cgroup, got, c.want)
		}
	}
	if owner.OwnsProcess(ctx, ref("stopped", "stopped"), core.ProcessInfo{PID: 1, Cgroup: "/docker/" + id}) {
		t.Error("a stopped container owns nothing")
	}
}
