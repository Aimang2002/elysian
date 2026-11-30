package alert

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/events"
	"github.com/Aimang2002/operations/internal/notify"
	"github.com/Aimang2002/operations/internal/registry"
	"github.com/Aimang2002/operations/internal/store/sqlite"
)

// Fake secrets: no response or error may ever contain them.
const (
	fakeNapcatToken = "fake-napcat-token-7f3a9c"
	fakeBarkKey     = "fake-bark-key-41d0e2"
)

var cst = time.FixedZone("CST", 8*3600)

// testClock is a manual clock: Now moves only with Add; tickers never fire
// (tests call Tick); AfterFunc uses real time (retry backoff, scaled down by
// RetryBase in the options).
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Add(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func (c *testClock) Set(t time.Time) {
	c.mu.Lock()
	c.now = t
	c.mu.Unlock()
}

func (c *testClock) AfterFunc(d time.Duration, f func()) core.Timer { return time.AfterFunc(d, f) }

type idleTicker struct{ ch chan time.Time }

func (t idleTicker) C() <-chan time.Time { return t.ch }
func (t idleTicker) Stop()               {}

func (c *testClock) NewTicker(time.Duration) core.Ticker { return idleTicker{ch: make(chan time.Time)} }

// fakeUnits is a unit table the tests edit directly.
type fakeUnits struct {
	mu    sync.Mutex
	views map[core.UnitID]registry.View
}

func newFakeUnits() *fakeUnits { return &fakeUnits{views: map[core.UnitID]registry.View{}} }

func (f *fakeUnits) List() []registry.View {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]registry.View, 0, len(f.views))
	for _, v := range f.views {
		out = append(out, v)
	}
	return out
}

func (f *fakeUnits) Get(id core.UnitID) (registry.View, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.views[id]
	return v, ok
}

func (f *fakeUnits) GetByName(name string) (registry.View, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, v := range f.views {
		if id.Name == name {
			return v, true
		}
	}
	return registry.View{}, false
}

func uid(name string) core.UnitID { return core.UnitID{Node: "local", Provider: "process", Name: name} }

// set stores a unit; ok makes it healthy and running, otherwise it is
// drifted (should run, failed).
func (f *fakeUnits) set(name string, ok bool, mod func(*registry.View)) {
	v := registry.View{ID: uid(name)}
	v.Unit.Metadata.Name = name
	v.Unit.Spec.Provider = "process"
	v.Unit.Spec.Enabled = true
	v.Status.Intent = core.IntentRunning
	if ok {
		v.Status.Phase, v.Status.Sync, v.Status.Health = core.PhaseRunning, core.SyncOK, core.HealthHealthy
	} else {
		v.Status.Phase, v.Status.Sync, v.Status.Drift = core.PhaseFailed, core.SyncDrifted, core.DriftShouldRun
	}
	if mod != nil {
		mod(&v)
	}
	f.mu.Lock()
	f.views[v.ID] = v
	f.mu.Unlock()
}

// request is one request the fake receiver got.
type request struct {
	Path   string
	Header http.Header
	Body   string
}

// receiver is a local fake of every notification service.
type receiver struct {
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []request
	fail int // answer the next fail requests with HTTP 500
}

func newReceiver(t *testing.T) *receiver {
	r := &receiver{}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		body, _ := io.ReadAll(q.Body)
		r.mu.Lock()
		r.reqs = append(r.reqs, request{Path: q.URL.Path, Header: q.Header.Clone(), Body: string(body)})
		failing := r.fail > 0
		if failing {
			r.fail--
		}
		r.mu.Unlock()
		if failing {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		switch {
		case strings.HasPrefix(q.URL.Path, "/qq/"):
			_, _ = io.WriteString(w, `{"status":"ok","retcode":0,"data":{"message_id":1}}`)
		case strings.HasPrefix(q.URL.Path, "/bark/"):
			_, _ = io.WriteString(w, `{"code":200,"message":"success"}`)
		case strings.HasPrefix(q.URL.Path, "/sc/"):
			_, _ = io.WriteString(w, `{"code":0,"message":""}`)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *receiver) all() []request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]request(nil), r.reqs...)
}

func (r *receiver) setFail(n int) {
	r.mu.Lock()
	r.fail = n
	r.mu.Unlock()
}

// wait waits until at least n requests arrived.
func (r *receiver) wait(t *testing.T, n int) []request {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got := r.all(); len(got) >= n {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("expected %d notification requests, got %d: %+v", n, len(r.all()), r.all())
	return nil
}

// none asserts that the count stays at n for a moment.
func (r *receiver) stays(t *testing.T, n int) {
	t.Helper()
	time.Sleep(50 * time.Millisecond)
	if got := r.all(); len(got) != n {
		t.Fatalf("expected %d notification requests, got %d: %+v", n, len(got), got)
	}
}

type harness struct {
	t      *testing.T
	home   string
	clock  *testClock
	store  *sqlite.Store
	bus    *events.Bus
	units  *fakeUnits
	recv   *receiver
	m      *Manager
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
}

// notifyYAML is the channel setup of the tests: qq and bark at the fake
// receiver; critical to both, warning and the boot report to qq.
func notifyYAML(url string, quiet bool, extra string) string {
	return `public_url: https://ops.example.test
channels:
  - {name: qq, type: qq, url: ` + url + `/qq, secret_ref: napcat_token, user_id: "10001"` + extra + `}
  - {name: bark, type: bark, url: ` + url + `/bark, secret_ref: bark_key}
routes:
  - {name: critical, match: {severities: [critical]}, channels: [qq, bark]}
  - {name: warning, match: {severities: [warning]}, channels: [qq]}
  - {name: boot-report, match: {rules: [boot_report]}, channels: [qq]}
quiet_hours: {enabled: ` + map[bool]string{true: "true", false: "false"}[quiet] + `, start: "23:00", end: "08:00"}
`
}

type harnessOpts struct {
	home   string
	units  *fakeUnits
	recv   *receiver
	start  time.Time
	notify string
	mod    func(*Options)
}

func newHarness(t *testing.T, o harnessOpts) *harness {
	t.Helper()
	h := &harness{t: t, home: o.home, units: o.units, recv: o.recv}
	if h.home == "" {
		h.home = t.TempDir()
	}
	if h.units == nil {
		h.units = newFakeUnits()
	}
	if h.recv == nil {
		h.recv = newReceiver(t)
	}
	start := o.start
	if start.IsZero() {
		start = time.Date(2026, 12, 1, 12, 0, 0, 0, cst)
	}
	h.clock = &testClock{now: start}
	notifyCfg := o.notify
	if notifyCfg == "" {
		notifyCfg = notifyYAML(h.recv.srv.URL, false, "")
	}
	write := func(name, data string, mode os.FileMode) {
		if err := os.WriteFile(filepath.Join(h.home, name), []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(NotifyFileName, notifyCfg, 0o640)
	write(notify.SecretsFileName, "napcat_token: "+fakeNapcatToken+"\nbark_key: "+fakeBarkKey+"\n", 0o600)
	var err error
	h.store, err = sqlite.Open(context.Background(), filepath.Join(h.home, "ops.db"), h.clock)
	if err != nil {
		t.Fatal(err)
	}
	h.bus = events.NewBus(h.clock, 0, nil)
	opts := Options{Home: h.home, Store: h.store, Boots: h.store, Bus: h.bus, Clock: h.clock, Units: h.units,
		Notifiers: notify.NewRegistry(nil), Secrets: notify.FileSecrets{Path: filepath.Join(h.home, notify.SecretsFileName)},
		Location: cst, BootID: "boot-1", BootSettled: true, StartupDelay: -1, RestartHold: -1, FlapHold: -1, RetryBase: time.Millisecond, SendTimeout: 2 * time.Second}
	if o.mod != nil {
		o.mod(&opts)
	}
	h.m = New(opts)
	h.ctx, h.cancel = context.WithCancel(context.Background())
	h.done = make(chan struct{})
	go func() { h.m.Run(h.ctx); close(h.done) }()
	t.Cleanup(h.stop)
	// Wait until the loop runs.
	if err := h.m.do(h.ctx, func(time.Time) {}); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *harness) stop() {
	if h.cancel == nil {
		return
	}
	h.cancel()
	<-h.done
	h.cancel = nil
	_ = h.store.Close()
}

// advance moves the clock and runs one tick.
func (h *harness) advance(d time.Duration) {
	h.t.Helper()
	h.clock.Add(d)
	if err := h.m.Tick(h.ctx); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) resync() {
	h.t.Helper()
	if err := h.m.Resync(h.ctx); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) active() []core.Alert { return h.m.Active() }

func (h *harness) stored(states ...core.AlertState) []core.Alert {
	h.t.Helper()
	list, err := h.store.ListAlerts(context.Background(), core.AlertQuery{States: states})
	if err != nil {
		h.t.Fatal(err)
	}
	return list
}

func (h *harness) timelineKinds(id string) []string {
	h.t.Helper()
	tl, err := h.store.AlertTimeline(context.Background(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, e := range tl {
		k := e.Kind
		if e.Channel != "" {
			k += ":" + e.Channel
		}
		if e.Recovery {
			k += "(recovery)"
		}
		if e.Reminder {
			k += "(reminder)"
		}
		out = append(out, k)
	}
	return out
}

// qqText extracts the message of a OneBot request.
func qqText(t *testing.T, r request) string {
	t.Helper()
	var body struct {
		Message string `json:"message"`
		UserID  int64  `json:"user_id"`
	}
	if err := json.Unmarshal([]byte(r.Body), &body); err != nil {
		t.Fatalf("qq body %q: %v", r.Body, err)
	}
	return body.Message
}

func byPrefix(reqs []request, prefix string) []request {
	var out []request
	for _, r := range reqs {
		if strings.HasPrefix(r.Path, prefix) {
			out = append(out, r)
		}
	}
	return out
}
