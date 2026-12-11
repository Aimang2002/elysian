package api_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/app"
	"github.com/Aimang2002/elysian/internal/auth"
	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/procfs"
)

const adminPassword = "correct horse battery"

type env struct {
	t    *testing.T
	home string
	app  *app.App
	srv  *httptest.Server
}

func fixture(t *testing.T, name string) string {
	p, err := filepath.Abs("../../testdata/fixtures/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func killLeftovers(home string) {
	entries, _ := os.ReadDir(filepath.Join(home, "run"))
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, _ := os.ReadFile(filepath.Join(home, "run", e.Name()))
		var rec struct {
			Process *struct {
				PGID int `json:"pgid"`
			} `json:"process"`
		}
		if json.Unmarshal(b, &rec) == nil && rec.Process != nil && rec.Process.PGID > 1 {
			_ = procfs.SignalGroup(rec.Process.PGID, syscall.SIGKILL)
		}
	}
}

func newEnv(t *testing.T, mod func(*config.Config)) *env {
	t.Helper()
	return newEnvWith(t, mod, nil)
}

// newEnvWith is newEnv with changes to the app options too.
func newEnvWith(t *testing.T, mod func(*config.Config), optMod func(*app.Options)) *env {
	t.Helper()
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(home) })
	cfg := config.Default(home)
	// Never the real Docker daemon (a dial of the default socket panics).
	cfg.Providers = map[string]config.ProviderConfig{"docker": {Socket: filepath.Join(home, "no-docker.sock")}}
	cfg.Reconcile.Interval = core.Duration(time.Second)
	cfg.HTTP.Heartbeat = core.Duration(200 * time.Millisecond)
	cfg.HTTP.RateLimit, cfg.HTTP.RateBurst = 1000, 1000
	cfg.Stats.Interval = core.Duration(time.Second)
	// Never the machine's own /proc, /sys or nvidia-smi (SPEC-0008 3.6).
	hostFixture(t, &cfg, "cloud")
	if mod != nil {
		mod(&cfg)
	}
	// Never the real systemd: buses that do not exist (a dial of a default
	// bus panics in tests).
	if _, ok := cfg.Providers["systemd"]; !ok {
		cfg.Providers["systemd"] = config.ProviderConfig{UserBus: "unix:path=" + filepath.Join(home, "no-user-bus"),
			SystemBus: "unix:path=" + filepath.Join(home, "no-system-bus")}
	}
	ctx, cancel := context.WithCancel(context.Background())
	opts := app.Options{
		BootID: func() (string, error) { return "boot-1", nil }, DisableHTTP: true,
		RepairBackoff: 200 * time.Millisecond, LogPoll: 20 * time.Millisecond,
		PasswordParams: auth.Params{Memory: 64, Time: 1, Threads: 1, KeyLen: 32, SaltLen: 16},
	}
	if optMod != nil {
		optMod(&opts)
	}
	a, err := app.New(ctx, cfg, opts)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	<-a.Ready()
	srv := httptest.NewServer(a.API.Handler())
	t.Cleanup(func() {
		srv.Close()
		cancel()
		<-done
	})
	if _, err := a.Auth.CreateUser(ctx, "admin", adminPassword, core.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	return &env{t: t, home: home, app: a, srv: srv}
}

func (e *env) token(scope core.Scope, kind core.TokenKind) string {
	_, secret, err := e.app.Auth.CreateToken(context.Background(), auth.TokenRequest{Name: string(scope), Kind: kind, Scopes: []core.Scope{scope}})
	if err != nil {
		e.t.Fatal(err)
	}
	return secret
}

// legacyAgentToken stores a pre-M5 token of kind agent (they can no longer
// be created through the API) with the admin template and returns its
// secret.
func (e *env) legacyAgentToken() string {
	secret, err := auth.NewPAT()
	if err != nil {
		e.t.Fatal(err)
	}
	now := time.Now()
	tok := core.Token{ID: "t_legacy_agent", Name: "legacy-ai", Kind: core.TokenKindAgent, SecretHash: auth.HashSecret(secret),
		Scopes: []core.Scope{}, Statements: core.TemplateStatements(core.TemplateAdmin), Template: core.TemplateAdmin,
		Format: core.TokenFormatPAT, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	if err := e.app.State.CreateToken(context.Background(), tok); err != nil {
		e.t.Fatal(err)
	}
	return secret
}

// client is an API client authenticated by token or cookie session.
type client struct {
	e     *env
	hc    *http.Client
	token string
	csrf  string
}

func (e *env) client(token string) *client {
	jar, _ := cookiejar.New(nil)
	return &client{e: e, hc: &http.Client{Jar: jar, Timeout: 30 * time.Second}, token: token}
}

type resp struct {
	status int
	header http.Header
	body   map[string]any
	raw    []byte
}

func (r resp) code() string {
	if e, ok := r.body["error"].(map[string]any); ok {
		c, _ := e["code"].(string)
		return c
	}
	return ""
}

func (c *client) do(method, path string, body any, hdr map[string]string) resp {
	c.e.t.Helper()
	var rd io.Reader
	ctype := ""
	switch b := body.(type) {
	case nil:
	case string:
		rd, ctype = strings.NewReader(b), "application/yaml"
	default:
		js, _ := json.Marshal(b)
		rd, ctype = bytes.NewReader(js), "application/json"
	}
	req, _ := http.NewRequest(method, c.e.srv.URL+"/api/v1"+path, rd)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := c.hc.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := resp{status: res.StatusCode, header: res.Header, raw: raw}
	_ = json.Unmarshal(raw, &out.body)
	return out
}

func (c *client) login(user, pw string) resp {
	r := c.do("POST", "/auth/login", map[string]string{"username": user, "password": pw}, nil)
	if r.status == 200 {
		c.csrf, _ = r.body["csrf_token"].(string)
	}
	return r
}

func unitYAML(t *testing.T, name string, enabled bool, extra string) string {
	return fmt.Sprintf("apiVersion: ops/v1\nkind: Unit\nmetadata: {name: %s, group: g}\nspec:\n  provider: process\n  enabled: %v\n%s  process:\n    command: [/bin/sh, %s]\n    restart: {delay: 200ms}\n    stop: {timeout: 2s}\n",
		name, enabled, extra, fixture(t, "service.sh"))
}

func (c *client) waitJob(id string) map[string]any {
	c.e.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		r := c.do("GET", "/jobs/"+id, nil, nil)
		switch r.body["state"] {
		case "succeeded", "failed", "rejected", "canceled":
			return r.body
		}
		time.Sleep(30 * time.Millisecond)
	}
	c.e.t.Fatalf("job %s did not finish", id)
	return nil
}

// submit posts a change, retrying while the reconciler's own job holds the
// unit, and waits for the job.
func (c *client) submit(method, path string, body any, hdr map[string]string) map[string]any {
	c.e.t.Helper()
	var r resp
	for i := 0; i < 100; i++ {
		r = c.do(method, path, body, hdr)
		if r.code() != "unit_busy" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if r.status != http.StatusAccepted {
		c.e.t.Fatalf("%s %s: %d %s", method, path, r.status, r.raw)
	}
	return c.waitJob(r.body["id"].(string))
}

func (c *client) waitUnit(path string, cond func(status map[string]any) bool) map[string]any {
	c.e.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var last map[string]any
	for time.Now().Before(deadline) {
		r := c.do("GET", path, nil, nil)
		if st, ok := r.body["status"].(map[string]any); ok {
			last = st
			if cond(st) {
				return st
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	c.e.t.Fatalf("unit %s never matched; last %v", path, last)
	return nil
}

// sseEvent is one parsed SSE message.
type sseEvent struct {
	id, typ, data string
}

// openSSE starts reading an SSE stream into a channel.
func (c *client) openSSE(ctx context.Context, path string, hdr map[string]string) (<-chan sseEvent, int) {
	req, _ := http.NewRequestWithContext(ctx, "GET", c.e.srv.URL+"/api/v1"+path, nil)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	ch := make(chan sseEvent, 1000)
	if res.StatusCode != 200 {
		res.Body.Close()
		close(ch)
		return ch, res.StatusCode
	}
	go func() {
		defer res.Body.Close()
		defer close(ch)
		sc := bufio.NewScanner(res.Body)
		var ev sseEvent
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if ev.typ != "" {
					ch <- ev
				}
				ev = sseEvent{}
			case strings.HasPrefix(line, ": "):
				ch <- sseEvent{typ: "comment", data: line[2:]}
			case strings.HasPrefix(line, "id: "):
				ev.id = line[4:]
			case strings.HasPrefix(line, "event: "):
				ev.typ = line[7:]
			case strings.HasPrefix(line, "data: "):
				ev.data = line[6:]
			}
		}
	}()
	return ch, 200
}

// hostFixture points the host sampler at testdata/host/<set> with a
// nvidia-smi that does not exist.
func hostFixture(t *testing.T, cfg *config.Config, set string) {
	t.Helper()
	dir, err := filepath.Abs("../../testdata/host/" + set)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Host.ProcRoot, cfg.Host.SysRoot = filepath.Join(dir, "proc"), filepath.Join(dir, "sys")
	cfg.Host.StatfsFile = filepath.Join(dir, "statfs")
	cfg.Host.NvidiaSMI = filepath.Join(cfg.Home, "no-nvidia-smi")
}
