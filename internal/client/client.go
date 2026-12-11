// Package client is a small HTTP client for the Elysian API, used by the
// CLI. It speaks the contract of api/openapi.yaml.
package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Aimang2002/elysian/internal/config"
)

// Error is an API error response.
type Error struct {
	Status  int            `json:"-"`
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Hint    string         `json:"hint"`
	Details map[string]any `json:"details"`
}

func (e *Error) Error() string {
	s := e.Code + ": " + e.Message
	if e.Hint != "" {
		s += "\nhint: " + e.Hint
	}
	return s
}

// Client talks to one manager.
type Client struct {
	Base  string
	Token string
	HTTP  *http.Client
}

// New creates a client for base (for example http://127.0.0.1:7790).
func New(base, token string) *Client {
	return &Client{Base: strings.TrimRight(base, "/"), Token: token, HTTP: &http.Client{Timeout: 60 * time.Second}}
}

// NewLocal creates a client for the manager's local unix socket: no token,
// the manager knows the caller by its uid (SPEC-0005 3.3).
func NewLocal(socket string) *Client {
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}}
	return &Client{Base: "http://elysian.local", HTTP: &http.Client{Timeout: 60 * time.Second, Transport: tr}}
}

// FromEnv builds the local CLI client. Without ELYSIAN_SERVER and ELYSIAN_TOKEN it
// uses the local socket ELYSIAN_HOME/run/elysian.sock when it exists (or
// run/hearth.sock or run/ops.sock, the names before the renames, when only one does; see
// config.ClientSocket). getenv should come from config.CompatEnv so that
// the old HEARTH_* and OPS_* names keep working. Otherwise:
// server ELYSIAN_SERVER, else the address the running manager wrote to
// run/http.addr, else config listen; token ELYSIAN_TOKEN, else
// ELYSIAN_HOME/cli-token (must not be readable by group or others).
func FromEnv(cfg config.Config, getenv func(string) string) (*Client, error) {
	if getenv("ELYSIAN_SERVER") == "" && getenv("ELYSIAN_TOKEN") == "" {
		if sock := cfg.ClientSocket(); sock != "" {
			return NewLocal(sock), nil
		}
	}
	base := getenv("ELYSIAN_SERVER")
	if base == "" {
		if b, err := os.ReadFile(cfg.HTTPAddrPath()); err == nil {
			base = strings.TrimSpace(string(b))
		}
	}
	if base == "" {
		base = "http://" + cfg.Listen
	}
	token := getenv("ELYSIAN_TOKEN")
	if token == "" {
		path := cfg.CLITokenPath()
		fi, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("no API token: set ELYSIAN_TOKEN or run `elysian admin init` (expected %s)", path)
		}
		if fi.Mode().Perm()&0o077 != 0 {
			return nil, fmt.Errorf("%s is accessible by other users (mode %v); run chmod 600 %s", path, fi.Mode().Perm(), filepath.Base(path))
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read API token: %w", err)
		}
		token = strings.TrimSpace(string(b))
	}
	return New(base, token), nil
}

// Request is one API call.
type Request struct {
	Method      string
	Path        string // below /api/v1
	Body        []byte
	ContentType string
	Header      map[string]string
}

func (c *Client) newReq(ctx context.Context, r Request) (*http.Request, error) {
	var body io.Reader
	if r.Body != nil {
		body = bytes.NewReader(r.Body)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, c.Base+"/api/v1"+r.Path, body)
	if err != nil {
		return nil, err
	}
	if r.ContentType != "" {
		req.Header.Set("Content-Type", r.ContentType)
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	for k, v := range r.Header {
		req.Header.Set(k, v)
	}
	return req, nil
}

// Do performs a call and decodes a JSON response into out (if not nil).
func (c *Client) Do(ctx context.Context, r Request, out any) error {
	req, err := c.newReq(ctx, r)
	if err != nil {
		return err
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach the manager at %s: %w", c.Base, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return err
	}
	if res.StatusCode >= 400 {
		var body struct {
			Error *Error `json:"error"`
		}
		if json.Unmarshal(data, &body) == nil && body.Error != nil {
			body.Error.Status = res.StatusCode
			return body.Error
		}
		return &Error{Status: res.StatusCode, Code: "http_" + fmt.Sprint(res.StatusCode), Message: strings.TrimSpace(string(data))}
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

// JSON is Do with a JSON body.
func (c *Client) JSON(ctx context.Context, method, path string, in, out any, hdr map[string]string) error {
	var b []byte
	if in != nil {
		var err error
		if b, err = json.Marshal(in); err != nil {
			return err
		}
	}
	ct := ""
	if b != nil {
		ct = "application/json"
	}
	return c.Do(ctx, Request{Method: method, Path: path, Body: b, ContentType: ct, Header: hdr}, out)
}

// Stream reads an SSE endpoint and calls fn for each event until ctx is
// done, the server closes the stream or fn returns an error.
func (c *Client) Stream(ctx context.Context, path string, fn func(event, data string) error) error {
	req, err := c.newReq(ctx, Request{Method: "GET", Path: path})
	if err != nil {
		return err
	}
	hc := *c.HTTP
	hc.Timeout = 0
	res, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach the manager at %s: %w", c.Base, err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		data, _ := io.ReadAll(res.Body)
		var body struct {
			Error *Error `json:"error"`
		}
		if json.Unmarshal(data, &body) == nil && body.Error != nil {
			return body.Error
		}
		return fmt.Errorf("stream: HTTP %d", res.StatusCode)
	}
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	var event, data string
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if event != "" {
				if err := fn(event, data); err != nil {
					return err
				}
			}
			event, data = "", ""
		case strings.HasPrefix(line, "event: "):
			event = line[7:]
		case strings.HasPrefix(line, "data: "):
			data = line[6:]
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return sc.Err()
}
