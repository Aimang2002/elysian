package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// Conn talks to the panel's REST API as an agent session (ADR-0016): over
// the local socket, delegated by the user running `elysian mcp --agent`, or
// over HTTPS with the agent's long-lived credential. It opens the session
// itself and renews it before it expires; it holds no permission of its
// own and caches no decision.
type Conn struct {
	base   string
	http   *http.Client
	ttl    time.Duration
	margin time.Duration
	now    func() time.Time
	// Exactly one of agent (local delegation) and credential (remote).
	agent      string
	credential string

	mu      sync.Mutex
	secret  string
	expires time.Time
	opened  int
}

// ConnOptions configures a connection.
type ConnOptions struct {
	// SessionTTL is asked for each session (default 1h, at most 8h).
	SessionTTL time.Duration
	// Now is the clock (tests).
	Now func() time.Time
}

func (o ConnOptions) fill() ConnOptions {
	if o.SessionTTL <= 0 {
		o.SessionTTL = time.Hour
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return o
}

// LocalConn connects through the local socket and delegates to agent.
func LocalConn(socket, agent string, o ConnOptions) *Conn {
	o = o.fill()
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}}
	return &Conn{base: "http://elysian.local", http: &http.Client{Timeout: 60 * time.Second, Transport: tr}, agent: agent,
		ttl: o.SessionTTL, margin: margin(o.SessionTTL), now: o.Now}
}

// RemoteConn connects to a panel over HTTPS with the credential in
// credentialFile, which must not be readable by others (mode 0600).
// Plain http is only accepted for loopback addresses.
func RemoteConn(rawURL, credentialFile string, o ConnOptions) (*Conn, error) {
	o = o.fill()
	u, err := url.Parse(strings.TrimRight(rawURL, "/"))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("--url %q is not a URL", rawURL)
	}
	if u.Scheme != "https" {
		host := u.Hostname()
		ip := net.ParseIP(host)
		if u.Scheme != "http" || (host != "localhost" && (ip == nil || !ip.IsLoopback())) {
			return nil, fmt.Errorf("--url must be https:// (plain http only for localhost)")
		}
	}
	cred, err := ReadCredential(credentialFile)
	if err != nil {
		return nil, err
	}
	return &Conn{base: u.String(), http: &http.Client{Timeout: 60 * time.Second}, credential: cred,
		ttl: o.SessionTTL, margin: margin(o.SessionTTL), now: o.Now}, nil
}

// ReadCredential reads an ops_agt_ credential file, refusing one that
// group or others can access.
func ReadCredential(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("credential file: %w", err)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("credential file %s has mode %v: it must be readable by you only (chmod 600 %s)", path, fi.Mode().Perm(), path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("credential file: %w", err)
	}
	c := strings.TrimSpace(string(b))
	if !strings.HasPrefix(c, "ops_agt_") {
		return "", fmt.Errorf("credential file %s does not hold an ops_agt_ agent credential", path)
	}
	return c, nil
}

// margin is how long before expiry a session is renewed.
func margin(ttl time.Duration) time.Duration {
	m := ttl / 5
	if m > 5*time.Minute {
		m = 5 * time.Minute
	}
	return m
}

// Base is the panel address (for links); "" over the local socket.
func (c *Conn) Base() string {
	if c.agent != "" {
		return ""
	}
	return c.base
}

// Sessions counts the sessions opened so far (tests, renewal).
func (c *Conn) Sessions() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.opened
}

// token returns a live session secret, opening or renewing it.
func (c *Conn) token(ctx context.Context, force bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !force && c.secret != "" && c.now().Before(c.expires.Add(-c.margin)) {
		return c.secret, nil
	}
	body := map[string]any{"ttl": c.ttl.String()}
	auth := ""
	if c.agent != "" {
		body["agent"] = c.agent
	} else {
		auth = c.credential
	}
	status, raw, err := c.raw(ctx, "POST", "/agents/session", nil, body, auth)
	if err != nil {
		return "", err
	}
	if status != http.StatusCreated {
		return "", fmt.Errorf("opening a session: HTTP %d: %s", status, strings.TrimSpace(string(raw)))
	}
	var out struct {
		Secret    string    `json:"secret"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Secret == "" {
		return "", fmt.Errorf("opening a session: unexpected answer")
	}
	c.secret, c.expires = out.Secret, out.ExpiresAt
	c.opened++
	return c.secret, nil
}

func (c *Conn) raw(ctx context.Context, method, path string, query url.Values, body any, bearer string) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(b)
	}
	u := c.base + "/api/v1" + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	req.Header.Set("User-Agent", "ops-mcp")
	res, err := c.http.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("cannot reach the panel: %w", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	return res.StatusCode, data, err
}

// Do calls the API as the session; a 401 renews the session once.
func (c *Conn) Do(ctx context.Context, method, path string, query url.Values, body any) (int, []byte, error) {
	tok, err := c.token(ctx, false)
	if err != nil {
		return 0, nil, err
	}
	status, raw, err := c.raw(ctx, method, path, query, body, tok)
	if err == nil && status == http.StatusUnauthorized {
		if tok, err = c.token(ctx, true); err != nil {
			return 0, nil, err
		}
		status, raw, err = c.raw(ctx, method, path, query, body, tok)
	}
	return status, raw, err
}
