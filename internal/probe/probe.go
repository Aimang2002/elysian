// Package probe implements the built-in health checks (tcp, http, cmd) and
// the scheduler that runs them with jitter and failure thresholds.
package probe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/procfs"
)

// Registry is the ProbeFactory registry.
type Registry = core.Registry[core.ProbeFactory]

// NewRegistry returns a registry with the built-in probe types.
func NewRegistry(clock core.Clock) *Registry {
	r := core.NewRegistry[core.ProbeFactory]("probe")
	_ = r.Register("tcp", TCP{clock: clock})
	_ = r.Register("http", HTTP{clock: clock})
	_ = r.Register("cmd", Cmd{clock: clock})
	return r
}

func unknownKeys(v *core.ValidationError, cfg map[string]any, allowed ...string) {
	ok := map[string]bool{}
	for _, a := range allowed {
		ok[a] = true
	}
	known := append(append([]string(nil), allowed...), core.GenericHealthKeys()...)
	keys := make([]string, 0, len(cfg))
	for k := range cfg {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !ok[k] {
			v.AddUnknown(k, k, known)
		}
	}
}

func result(clock core.Clock, start time.Time, err error) core.ProbeResult {
	r := core.ProbeResult{OK: err == nil, Time: clock.Now(), Duration: clock.Now().Sub(start)}
	if err != nil {
		r.Message = err.Error()
	}
	return r
}

// TCP succeeds when a TCP connection can be opened. Keys: port (required),
// host (default 127.0.0.1).
type TCP struct{ clock core.Clock }

// Type implements core.ProbeFactory.
func (TCP) Type() string { return "tcp" }

func tcpConfig(h core.HealthSpec) (string, int, *core.ValidationError) {
	v := &core.ValidationError{}
	unknownKeys(v, h.Config, "host", "port")
	host := "127.0.0.1"
	if x, ok := h.Config["host"]; ok {
		s, isStr := x.(string)
		if !isStr || s == "" {
			v.AddC("host", core.FieldInvalid, nil, "must be a host name or address")
		} else {
			host = s
		}
	}
	port, ok := h.Config["port"].(int)
	if !ok || port < 1 || port > 65535 {
		v.AddC("port", core.FieldRange, core.P("min", "1", "max", "65535"), "required: a port between 1 and 65535")
	}
	return host, port, v
}

// Fields implements core.ProbeFields.
func (TCP) Fields() map[string]any {
	return map[string]any{
		"host": map[string]any{"type": "string", "title": "主机", "default": "127.0.0.1", "x-ops-order": 20},
		"port": map[string]any{"type": "integer", "minimum": 1, "maximum": 65535, "title": "端口", "x-ops-order": 21},
	}
}

// Validate implements core.ProbeFactory.
func (TCP) Validate(h core.HealthSpec) error {
	_, _, v := tcpConfig(h)
	return v.Err()
}

// New implements core.ProbeFactory.
func (t TCP) New(h core.HealthSpec) (core.Probe, error) {
	host, port, v := tcpConfig(h)
	if err := v.Err(); err != nil {
		return nil, err
	}
	return tcpProbe{clock: t.clock, addr: net.JoinHostPort(host, strconv.Itoa(port))}, nil
}

type tcpProbe struct {
	clock core.Clock
	addr  string
}

func (p tcpProbe) Check(ctx context.Context) core.ProbeResult {
	start := p.clock.Now()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", p.addr)
	if err == nil {
		_ = conn.Close()
	}
	return result(p.clock, start, err)
}

// HTTP succeeds when a GET returns an expected status and, optionally, the
// body contains a string. A failure reports only up or down, the status
// code and the kind of failure, never the answer's content (SPEC-0013 B2). Keys: url (required), expect_status (list,
// default any 2xx/3xx), body_contains.
type HTTP struct{ clock core.Clock }

// Type implements core.ProbeFactory.
func (HTTP) Type() string { return "http" }

type httpConfig struct {
	url      string
	statuses []int
	contains string
}

func parseHTTP(h core.HealthSpec) (httpConfig, *core.ValidationError) {
	v := &core.ValidationError{}
	unknownKeys(v, h.Config, "url", "expect_status", "body_contains")
	var c httpConfig
	s, _ := h.Config["url"].(string)
	if u, err := url.Parse(s); s == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		v.AddC("url", core.FieldRequired, core.P("example", "http://127.0.0.1:8080/health"), "required: an http:// or https:// URL")
	}
	c.url = s
	if x, ok := h.Config["expect_status"]; ok {
		list, isList := x.([]any)
		if !isList || len(list) == 0 {
			v.AddC("expect_status", core.FieldEmpty, nil, "must be a non-empty list of status codes")
		}
		for i, item := range list {
			code, isInt := item.(int)
			if !isInt || code < 100 || code > 599 {
				v.AddC("expect_status."+strconv.Itoa(i), core.FieldRange, core.P("min", "100", "max", "599"), "must be an HTTP status code")
				continue
			}
			c.statuses = append(c.statuses, code)
		}
	}
	if x, ok := h.Config["body_contains"]; ok {
		s, isStr := x.(string)
		if !isStr {
			v.AddC("body_contains", core.FieldType, core.P("expected", "string"), "must be a string")
		}
		c.contains = s
	}
	return c, v
}

// Fields implements core.ProbeFields.
func (HTTP) Fields() map[string]any {
	return map[string]any{
		"url":           map[string]any{"type": "string", "title": "地址", "x-ops-placeholder": "http://127.0.0.1:8080/health", "x-ops-order": 20},
		"expect_status": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "title": "期望的状态码", "description": "留空为任何 2xx/3xx。", "x-ops-widget": "tags", "x-ops-order": 21},
		"body_contains": map[string]any{"type": "string", "title": "响应应包含", "x-ops-order": 22},
	}
}

// Validate implements core.ProbeFactory.
func (HTTP) Validate(h core.HealthSpec) error {
	_, v := parseHTTP(h)
	return v.Err()
}

// New implements core.ProbeFactory.
func (f HTTP) New(h core.HealthSpec) (core.Probe, error) {
	c, v := parseHTTP(h)
	if err := v.Err(); err != nil {
		return nil, err
	}
	client := &http.Client{
		// Health checks do not follow redirects: a 3xx is an answer.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return httpProbe{clock: f.clock, cfg: c, client: client}, nil
}

type httpProbe struct {
	clock  core.Clock
	cfg    httpConfig
	client *http.Client
}

func (p httpProbe) Check(ctx context.Context) core.ProbeResult {
	start := p.clock.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.cfg.url, nil)
	if err != nil {
		return result(p.clock, start, errors.New("invalid url"))
	}
	resp, err := p.client.Do(req)
	if err != nil {
		// Only the kind of failure: never what the other side sent.
		return result(p.clock, start, errors.New(failure(err)))
	}
	defer resp.Body.Close()
	ok := resp.StatusCode >= 200 && resp.StatusCode < 400
	if len(p.cfg.statuses) > 0 {
		ok = false
		for _, s := range p.cfg.statuses {
			if s == resp.StatusCode {
				ok = true
			}
		}
	}
	if !ok {
		return result(p.clock, start, fmt.Errorf("unexpected status %d", resp.StatusCode))
	}
	if p.cfg.contains != "" {
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return result(p.clock, start, fmt.Errorf("reading the answer: %s", failure(err)))
		}
		if !strings.Contains(string(body), p.cfg.contains) {
			return result(p.clock, start, fmt.Errorf("body does not contain %q", p.cfg.contains))
		}
	}
	return result(p.clock, start, nil)
}

// Cmd succeeds when the command exits with status 0. Keys: command (list,
// required; argv[0] absolute or found in PATH), cwd (absolute).
type Cmd struct{ clock core.Clock }

// Type implements core.ProbeFactory.
func (Cmd) Type() string { return "cmd" }

func parseCmd(h core.HealthSpec) ([]string, string, *core.ValidationError) {
	v := &core.ValidationError{}
	unknownKeys(v, h.Config, "command", "cwd")
	var argv []string
	list, ok := h.Config["command"].([]any)
	if !ok || len(list) == 0 {
		v.AddC("command", core.FieldRequired, nil, "required: a non-empty list, for example [/usr/bin/test, -f, /tmp/ready]")
	}
	for i, item := range list {
		s, isStr := item.(string)
		if !isStr {
			v.AddC("command."+strconv.Itoa(i), core.FieldType, core.P("expected", "string"), "must be a string")
			continue
		}
		argv = append(argv, s)
	}
	cwd, _ := h.Config["cwd"].(string)
	if _, present := h.Config["cwd"]; present && !filepath.IsAbs(cwd) {
		v.AddC("cwd", core.FieldAbsolutePath, nil, "must be an absolute path")
	}
	return argv, cwd, v
}

// Fields implements core.ProbeFields.
func (Cmd) Fields() map[string]any {
	return map[string]any{
		"command": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "title": "检查命令", "description": "退出码为 0 即健康。", "x-ops-widget": "args", "x-ops-order": 20},
		"cwd":     map[string]any{"type": "string", "title": "工作目录", "x-ops-order": 21},
	}
}

// Validate implements core.ProbeFactory.
func (Cmd) Validate(h core.HealthSpec) error {
	_, _, v := parseCmd(h)
	return v.Err()
}

// New implements core.ProbeFactory.
func (f Cmd) New(h core.HealthSpec) (core.Probe, error) {
	argv, cwd, v := parseCmd(h)
	if err := v.Err(); err != nil {
		return nil, err
	}
	return cmdProbe{clock: f.clock, argv: argv, cwd: cwd}, nil
}

type cmdProbe struct {
	clock core.Clock
	argv  []string
	cwd   string
}

func (p cmdProbe) Check(ctx context.Context) core.ProbeResult {
	start := p.clock.Now()
	cmd := exec.CommandContext(ctx, p.argv[0], p.argv[1:]...)
	cmd.Dir = p.cwd
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	// Run the check in its own process group so a timeout kills
	// everything it spawned, through the guarded helper.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		err := procfs.SignalGroup(cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, procfs.ErrNotFound) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		err = fmt.Errorf("timed out: %w", ctx.Err())
	}
	return result(p.clock, start, err)
}
