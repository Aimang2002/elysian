package docker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// APIVersion is the pinned Engine API version every request uses
// (ADR-0011). The daemon's supported range must include it.
const APIVersion = "1.44"

// The complete list of Engine API endpoints this provider calls (spec A1).
// There is no code for any other endpoint; the fake daemon used by the
// tests rejects everything else.
const (
	epVersion = "GET /version"
	epList    = "GET /containers/json"
	epInspect = "GET /containers/{name}/json"
	epStart   = "POST /containers/{name}/start"
	epStop    = "POST /containers/{name}/stop"
	epRestart = "POST /containers/{name}/restart"
	epUpdate  = "POST /containers/{name}/update"
	epLogs    = "GET /containers/{name}/logs"
	epStats   = "GET /containers/{name}/stats"
	epEvents  = "GET /events"
)

// Endpoints is the allowlist, for documentation and tests.
var Endpoints = []string{epVersion, epList, epInspect, epStart, epStop, epRestart, epUpdate, epLogs, epStats, epEvents}

// errUnavailable wraps failures to reach the daemon or to agree on the
// API version: units are then unknown with docker_unavailable.
type unavailableError struct{ detail, cause string }

// Causes of docker_unavailable (reason param "cause").
const (
	causeSocketMissing      = "socket_missing"
	causePermissionDenied   = "permission_denied"
	causeConnectionRefused  = "connection_refused"
	causeVersionUnsupported = "api_version_unsupported"
	causeTimeout            = "timeout"
	causeOther              = "other"
)

// classify names why the daemon could not be used.
func classify(err error) string {
	var ue *unavailableError
	if errors.As(err, &ue) && ue.cause != "" {
		return ue.cause
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "no such file or directory"):
		return causeSocketMissing
	case strings.Contains(msg, "permission denied"):
		return causePermissionDenied
	case strings.Contains(msg, "connection refused"):
		return causeConnectionRefused
	case errors.Is(err, context.DeadlineExceeded), strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline exceeded"):
		return causeTimeout
	}
	return causeOther
}

func (e *unavailableError) Error() string { return "docker unavailable: " + e.detail }

// errNotFound: the container does not exist.
var errNotFound = errors.New("no such container")

// client talks to the Engine API over a unix socket.
type client struct {
	http    *http.Client // bounded requests
	stream  *http.Client // long-lived streams (logs, events): no overall timeout
	timeout time.Duration
	socket  string
}

// DefaultSocket is the Docker daemon's usual socket.
const DefaultSocket = "/var/run/docker.sock"

// forbidDefaultEnv, when set to 1, makes dialling DefaultSocket panic: the
// end-to-end tests run the real binary with it, so a test that forgot to
// point the provider at a fake daemon fails instead of talking to the
// real one. Test binaries (testing.Testing) always forbid it.
const forbidDefaultEnv = "ELYSIAN_TEST_FORBID_DEFAULT_DOCKER"

func checkSocketAllowed(socket string) {
	if socket == DefaultSocket && (testing.Testing() || os.Getenv(forbidDefaultEnv) == "1") {
		panic("docker provider: a test dialled the real Docker socket " + DefaultSocket + "; configure providers.docker.socket")
	}
}

func newClient(socket string, timeout time.Duration) *client {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		checkSocketAllowed(socket)
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}
	tr := &http.Transport{DialContext: dial, MaxIdleConns: 4, IdleConnTimeout: 30 * time.Second, DisableCompression: true}
	return &client{http: &http.Client{Transport: tr, Timeout: timeout}, stream: &http.Client{Transport: tr}, timeout: timeout, socket: socket}
}

// path builds a versioned request path; name is escaped.
func vpath(p string, name string) string {
	return "/v" + APIVersion + strings.Replace(p, "{name}", url.PathEscape(name), 1)
}

func (c *client) do(ctx context.Context, hc *http.Client, method, path string, q url.Values, body any) (*http.Response, error) {
	checkSocketAllowed(c.socket) // in the caller's goroutine, before any dial
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = strings.NewReader(string(b))
	}
	u := "http://docker" + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &unavailableError{detail: err.Error()}
	}
	return resp, nil
}

// apiError turns an error response into an error; 404 is errNotFound.
func apiError(resp *http.Response) error {
	defer resp.Body.Close()
	var m struct {
		Message string `json:"message"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&m)
	if resp.StatusCode == http.StatusNotFound {
		return errNotFound
	}
	if m.Message == "" {
		m.Message = resp.Status
	}
	return fmt.Errorf("docker: %s", m.Message)
}

type versionInfo struct {
	Version       string `json:"Version"`
	APIVersion    string `json:"ApiVersion"`
	MinAPIVersion string `json:"MinAPIVersion"`
}

// version reads the daemon version and checks APIVersion is supported.
func (c *client) version(ctx context.Context) (versionInfo, error) {
	resp, err := c.do(ctx, c.http, http.MethodGet, "/version", nil, nil)
	if err != nil {
		return versionInfo{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return versionInfo{}, &unavailableError{detail: apiError(resp).Error()}
	}
	defer resp.Body.Close()
	var v versionInfo
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return versionInfo{}, &unavailableError{detail: "bad version response: " + err.Error()}
	}
	if !versionInRange(APIVersion, v.MinAPIVersion, v.APIVersion) {
		return v, &unavailableError{cause: causeVersionUnsupported, detail: fmt.Sprintf("daemon supports API %s..%s, this panel needs %s", v.MinAPIVersion, v.APIVersion, APIVersion)}
	}
	return v, nil
}

func versionInRange(want, lo, hi string) bool {
	cmp := func(a, b string) int {
		pa, pb := strings.SplitN(a, ".", 2), strings.SplitN(b, ".", 2)
		for i := 0; i < 2; i++ {
			var x, y int
			if i < len(pa) {
				x, _ = strconv.Atoi(pa[i])
			}
			if i < len(pb) {
				y, _ = strconv.Atoi(pb[i])
			}
			if x != y {
				if x < y {
					return -1
				}
				return 1
			}
		}
		return 0
	}
	return (lo == "" || cmp(want, lo) >= 0) && (hi == "" || cmp(want, hi) <= 0)
}

// listed is the whitelisted part of a container list entry.
type listed struct {
	ID    string   `json:"Id"`
	Names []string `json:"Names"`
	State string   `json:"State"`
}

func (c *client) list(ctx context.Context) ([]listed, error) {
	resp, err := c.do(ctx, c.http, http.MethodGet, vpath("/containers/json", ""), url.Values{"all": {"1"}}, nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, apiError(resp)
	}
	defer resp.Body.Close()
	var out []listed
	return out, json.NewDecoder(resp.Body).Decode(&out)
}

// inspected is the whitelisted part of a container inspect. Decoding into
// it drops everything else; in particular Config.Env, Config.Cmd, Args,
// Mounts and HostConfig.Binds are never read into memory structures,
// stored or returned (spec A1).
type inspected struct {
	ID           string `json:"Id"`
	Name         string `json:"Name"`
	Created      string `json:"Created"`
	RestartCount int    `json:"RestartCount"`
	State        struct {
		Status     string `json:"Status"`
		Running    bool   `json:"Running"`
		Paused     bool   `json:"Paused"`
		Restarting bool   `json:"Restarting"`
		OOMKilled  bool   `json:"OOMKilled"`
		Dead       bool   `json:"Dead"`
		Pid        int    `json:"Pid"`
		ExitCode   int    `json:"ExitCode"`
		StartedAt  string `json:"StartedAt"`
		FinishedAt string `json:"FinishedAt"`
		Health     *struct {
			Status string `json:"Status"`
		} `json:"Health"`
	} `json:"State"`
	Config struct {
		Image string `json:"Image"`
		Tty   bool   `json:"Tty"`
	} `json:"Config"`
	HostConfig struct {
		RestartPolicy struct {
			Name              string `json:"Name"`
			MaximumRetryCount int    `json:"MaximumRetryCount"`
		} `json:"RestartPolicy"`
		NetworkMode string `json:"NetworkMode"`
		LogConfig   struct {
			Type string `json:"Type"`
		} `json:"LogConfig"`
	} `json:"HostConfig"`
	NetworkSettings struct {
		Ports map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string `json:"HostPort"`
		} `json:"Ports"`
	} `json:"NetworkSettings"`
}

func (c *client) inspect(ctx context.Context, name string) (inspected, error) {
	resp, err := c.do(ctx, c.http, http.MethodGet, vpath("/containers/{name}/json", name), nil, nil)
	if err != nil {
		return inspected{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return inspected{}, apiError(resp)
	}
	defer resp.Body.Close()
	var out inspected
	return out, json.NewDecoder(resp.Body).Decode(&out)
}

// action posts start, stop or restart; 304 (already in that state) is
// success.
func (c *client) action(ctx context.Context, verb, name string, timeout time.Duration) error {
	q := url.Values{}
	if timeout > 0 && verb != "start" {
		q.Set("t", strconv.Itoa(int((timeout+time.Second-1)/time.Second)))
	}
	// Stop and restart may take the container's whole grace period.
	cctx, cancel := context.WithTimeout(ctx, c.timeout+timeout+30*time.Second)
	defer cancel()
	resp, err := c.do(cctx, c.stream, http.MethodPost, vpath("/containers/{name}/"+verb, name), q, nil)
	if err != nil {
		return err
	}
	switch resp.StatusCode {
	case http.StatusNoContent, http.StatusNotModified, http.StatusOK:
		resp.Body.Close()
		return nil
	}
	return apiError(resp)
}

// updateRestartPolicy changes only the restart policy.
func (c *client) updateRestartPolicy(ctx context.Context, name, policy string, maxRetry int) error {
	body := map[string]any{"RestartPolicy": map[string]any{"Name": policy, "MaximumRetryCount": maxRetry}}
	resp, err := c.do(ctx, c.http, http.MethodPost, vpath("/containers/{name}/update", name), nil, body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return apiError(resp)
	}
	resp.Body.Close()
	return nil
}

// statsSample is the whitelisted part of a one-shot stats response.
type statsSample struct {
	Read     string `json:"read"`
	CPUStats struct {
		CPUUsage struct {
			TotalUsage uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
		SystemUsage uint64 `json:"system_cpu_usage"`
		OnlineCPUs  int    `json:"online_cpus"`
	} `json:"cpu_stats"`
	MemoryStats struct {
		Usage uint64            `json:"usage"`
		Stats map[string]uint64 `json:"stats"`
	} `json:"memory_stats"`
	PidsStats struct {
		Current int `json:"current"`
	} `json:"pids_stats"`
}

func (c *client) stats(ctx context.Context, name string) (statsSample, error) {
	q := url.Values{"stream": {"false"}, "one-shot": {"true"}}
	resp, err := c.do(ctx, c.http, http.MethodGet, vpath("/containers/{name}/stats", name), q, nil)
	if err != nil {
		return statsSample{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return statsSample{}, apiError(resp)
	}
	defer resp.Body.Close()
	var s statsSample
	return s, json.NewDecoder(resp.Body).Decode(&s)
}

// logs opens a log stream; the caller closes the body.
func (c *client) logs(ctx context.Context, name string, tail int, follow bool, since string) (io.ReadCloser, error) {
	q := url.Values{"stdout": {"1"}, "stderr": {"1"}, "timestamps": {"1"}}
	if tail > 0 {
		q.Set("tail", strconv.Itoa(tail))
	} else if since == "" {
		q.Set("tail", "0")
	}
	if follow {
		q.Set("follow", "1")
	}
	if since != "" {
		q.Set("since", since)
	}
	resp, err := c.do(ctx, c.stream, http.MethodGet, vpath("/containers/{name}/logs", name), q, nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, apiError(resp)
	}
	return resp.Body, nil
}

// event is the whitelisted part of an Engine API event.
type event struct {
	Type   string `json:"Type"`
	Action string `json:"Action"`
	Actor  struct {
		ID         string            `json:"ID"`
		Attributes map[string]string `json:"Attributes"`
	} `json:"Actor"`
}

// events opens the container event stream and returns a scanner of
// decoded events; the caller closes the body.
func (c *client) events(ctx context.Context) (io.ReadCloser, *json.Decoder, error) {
	q := url.Values{"filters": {`{"type":["container"]}`}}
	resp, err := c.do(ctx, c.stream, http.MethodGet, vpath("/events", ""), q, nil)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, &unavailableError{detail: apiError(resp).Error()}
	}
	return resp.Body, json.NewDecoder(bufio.NewReader(resp.Body)), nil
}
