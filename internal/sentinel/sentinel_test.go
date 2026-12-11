package sentinel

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
	"sync/atomic"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

type manualClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *manualClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *manualClock) Add(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}
func (c *manualClock) AfterFunc(d time.Duration, f func()) core.Timer { return time.AfterFunc(d, f) }
func (c *manualClock) NewTicker(time.Duration) core.Ticker            { return idle{make(chan time.Time)} }

type idle struct{ ch chan time.Time }

func (t idle) C() <-chan time.Time { return t.ch }
func (t idle) Stop()               {}

type secrets map[string]string

func (m secrets) Secret(n string) (string, bool, error) { v, ok := m[n]; return v, ok, nil }

// messages is a fake Bark server collecting titles and bodies.
type messages struct {
	mu   sync.Mutex
	list []map[string]any
	path []string
}

func (m *messages) titles() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, x := range m.list {
		out = append(out, x["title"].(string))
	}
	return out
}

func TestSentinelOutageAndRecovery(t *testing.T) {
	var up atomic.Bool
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !up.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	}))
	defer health.Close()
	got := &messages{}
	bark := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		got.mu.Lock()
		got.list = append(got.list, body)
		got.path = append(got.path, r.URL.Path)
		got.mu.Unlock()
		_, _ = io.WriteString(w, `{"code":200}`)
	}))
	defer bark.Close()

	clock := &manualClock{now: time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)}
	s, err := New(Options{Clock: clock, Secrets: secrets{"bark_key": "sentinel-fake-key"}, Location: time.UTC,
		Config: Config{URL: health.URL, Channels: []Channel{{ChannelConfig: core.ChannelConfig{Name: "bark", Type: "bark", URL: bark.URL, SecretRef: "bark_key"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	up.Store(true)
	s.Step(ctx)
	if len(got.titles()) != 0 || s.Down() {
		t.Fatal("healthy: nothing to say")
	}
	up.Store(false)
	for i := 0; i < 2; i++ {
		clock.Add(time.Minute)
		s.Step(ctx)
	}
	if len(got.titles()) != 0 {
		t.Fatalf("two failures are not an outage yet: %v", got.titles())
	}
	clock.Add(time.Minute)
	s.Step(ctx) // third failure
	if titles := got.titles(); len(titles) != 1 || !strings.Contains(titles[0], "服务器失联") || !s.Down() {
		t.Fatalf("after three failures: %v", titles)
	}
	if got.path[0] != "/sentinel-fake-key" || got.list[0]["level"] != "timeSensitive" {
		t.Fatalf("bark request: %v %v", got.path[0], got.list[0])
	}
	// Reminders every 30 minutes while down.
	for i := 0; i < 29; i++ {
		clock.Add(time.Minute)
		s.Step(ctx)
	}
	if n := len(got.titles()); n != 1 {
		t.Fatalf("no reminder before 30 minutes, got %d messages", n)
	}
	clock.Add(time.Minute)
	s.Step(ctx)
	if titles := got.titles(); len(titles) != 2 || !strings.Contains(titles[1], "仍然失联") {
		t.Fatalf("reminder: %v", titles)
	}
	// Recovery with the outage's length (from the first failure).
	up.Store(true)
	clock.Add(time.Minute)
	s.Step(ctx)
	titles := got.titles()
	if len(titles) != 3 || !strings.Contains(titles[2], "服务器已恢复") || s.Down() {
		t.Fatalf("recovery: %v", titles)
	}
	if body := got.list[2]["body"].(string); !strings.Contains(body, "失联 33 分钟") {
		t.Fatalf("recovery body: %s", body)
	}
	// A single failure afterwards does not alert.
	up.Store(false)
	clock.Add(time.Minute)
	s.Step(ctx)
	if len(got.titles()) != 3 {
		t.Fatal("one failure after recovery must not alert")
	}
}

func TestSentinelStartupNoticeAndConfig(t *testing.T) {
	got := &messages{}
	sc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		got.mu.Lock()
		got.list = append(got.list, body)
		got.path = append(got.path, r.URL.Path)
		got.mu.Unlock()
		_, _ = io.WriteString(w, `{"code":0}`)
	}))
	defer sc.Close()
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer health.Close()
	s, err := New(Options{Clock: &manualClock{now: time.Now()}, Secrets: secrets{"sc": "SCTfake"},
		Config: Config{URL: health.URL, Channels: []Channel{{ChannelConfig: core.ChannelConfig{Name: "sc", Type: "serverchan", URL: sc.URL, SecretRef: "sc"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for len(got.titles()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if titles := got.titles(); len(titles) != 1 || !strings.Contains(titles[0], "哨兵已启动") || got.path[0] != "/SCTfake.send" {
		t.Fatalf("startup notice: %v %v", titles, got.path)
	}
	// Only channels that do not depend on the server.
	const healthURL = "https://panel.example.com/api/v1/healthz"
	for _, bad := range []Config{
		{URL: healthURL},
		{URL: healthURL, Channels: []Channel{{ChannelConfig: core.ChannelConfig{Name: "q", Type: "qq", URL: "http://x", UserID: "1"}}}},
		{URL: healthURL, Channels: []Channel{{ChannelConfig: core.ChannelConfig{Name: "b", Type: "bark"}}}}, // no secret_ref
	} {
		if _, err := New(Options{Config: bad}); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

// TestResolveDir: ~/.config/elysian-sentinel, or ~/.config/ops-sentinel
// (the name before SPEC-0011) while only the old directory exists.
func TestResolveDir(t *testing.T) {
	base := t.TempDir()
	newDir, oldDir := filepath.Join(base, "elysian-sentinel"), filepath.Join(base, "ops-sentinel")
	if got := resolveDir(base); got != newDir {
		t.Fatalf("neither exists: %q", got)
	}
	if err := os.Mkdir(oldDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := resolveDir(base); got != oldDir {
		t.Fatalf("only the old one: %q", got)
	}
	hearthDir := filepath.Join(base, "hearth-sentinel") // SPEC-0016
	if err := os.Mkdir(hearthDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := resolveDir(base); got != hearthDir {
		t.Fatalf("hearth-sentinel before ops-sentinel: %q", got)
	}
	if err := os.Mkdir(newDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := resolveDir(base); got != newDir {
		t.Fatalf("both: %q", got)
	}
	t.Setenv("XDG_CONFIG_HOME", base)
	if got := DefaultDir(); got != newDir {
		t.Fatalf("DefaultDir with XDG_CONFIG_HOME: %q", got)
	}
}

// TestSentinelNeedsURL (SPEC-0014): there is no built-in health address;
// a config without url, or with one that is not an absolute http(s)
// address, is refused with a message naming the field.
func TestSentinelNeedsURL(t *testing.T) {
	ch := []Channel{{ChannelConfig: core.ChannelConfig{Name: "sc", Type: "serverchan", URL: "http://127.0.0.1:1", SecretRef: "sc"}}}
	for _, u := range []string{"", "panel.example.com/api/v1/healthz", "ftp://panel.example.com/", "https://"} {
		_, err := New(Options{Config: Config{URL: u, Channels: ch}})
		if err == nil || !strings.Contains(err.Error(), "url") {
			t.Fatalf("url %q: %v", u, err)
		}
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("channels:\n  - {name: sc, type: serverchan, secret_ref: sc}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "url is required") {
		t.Fatalf("load without url: %v", err)
	}
	if _, err := New(Options{Config: Config{URL: "https://panel.example.com/api/v1/healthz", Channels: ch}}); err != nil {
		t.Fatal(err)
	}
}
