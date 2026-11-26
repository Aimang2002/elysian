// Package dockertest is a fake Docker daemon serving exactly the Engine
// API subset the docker provider uses, on a unix socket. Every other path
// (create, delete, exec, pull, networks, volumes, ...) is recorded as a
// violation and refused, which is how the tests prove the provider's
// endpoint allowlist (spec A1). It is used by the Go tests and by the
// fake-docker development tool. Containers carry fake secrets in their
// environment, command line and mounts so tests can assert they never
// leave the provider.
package dockertest

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PinnedVersion is the API version the provider must use.
const PinnedVersion = "1.44"

// Secret is the fake secret every seeded container carries.
const Secret = "fake-secret-7f3a9c41-not-a-real-key"

// Container is a fake container. Fields mirror the Engine API.
type Container struct {
	ID            string
	Name          string
	Image         string
	Status        string // created, running, restarting, removing, exited, dead, paused
	ExitCode      int
	OOMKilled     bool
	Pid           int
	Created       time.Time
	StartedAt     time.Time
	FinishedAt    time.Time
	RestartCount  int
	RestartPolicy string // no, always, unless-stopped, on-failure
	MaxRetry      int
	Tty           bool
	LogDriver     string // json-file (default), none, syslog, ...
	// Health is the HEALTHCHECK status ("" = no healthcheck).
	Health      string
	Env         []string
	Cmd         []string
	MountSource string
	// Ports maps "80/tcp" to a host port.
	Ports       map[string]string
	NetworkMode string

	logs []logEntry
	cpu  uint64
}

type logEntry struct {
	t      time.Time
	stream byte
	text   string
}

// Event is an Engine API event.
type Event struct {
	Type   string `json:"Type"`
	Action string `json:"Action"`
	Actor  struct {
		ID         string            `json:"ID"`
		Attributes map[string]string `json:"Attributes"`
	} `json:"Actor"`
	Time     int64 `json:"time"`
	TimeNano int64 `json:"timeNano"`
}

// Server is the fake daemon.
type Server struct {
	mu         sync.Mutex
	socket     string
	containers map[string]*Container
	apiVersion string
	minVersion string
	violations []string
	requests   []string
	subs       map[chan Event]struct{}
	logGen     int // bumped to cut every log follower
	logWake    *sync.Cond
	nextPid    int
	sysCPU     uint64
	ln         net.Listener
	srv        *http.Server
	done       chan struct{} // closed when srv.Serve has returned
	// OnViolation is called for every refused request (tests: t.Errorf).
	OnViolation func(string)
	// Now is the clock (default time.Now).
	Now func() time.Time
}

// New starts a fake daemon on socket.
func New(socket string) (*Server, error) {
	s := &Server{socket: socket, containers: map[string]*Container{}, apiVersion: "1.54", minVersion: "1.40",
		subs: map[chan Event]struct{}{}, nextPid: 40000, Now: time.Now}
	s.logWake = sync.NewCond(&s.mu)
	return s, s.Listen()
}

// Listen (re)starts serving on the socket (after Close: "daemon back").
func (s *Server) Listen() error {
	_ = os.Remove(s.socket)
	ln, err := net.Listen("unix", s.socket)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: http.HandlerFunc(s.serve), ReadHeaderTimeout: 5 * time.Second}
	done := make(chan struct{})
	s.mu.Lock()
	s.ln, s.srv, s.done = ln, srv, done
	s.mu.Unlock()
	go func() {
		defer close(done)
		_ = srv.Serve(ln)
	}()
	return nil
}

// Close stops serving ("daemon gone"): open streams end, connections are
// refused until Listen.
func (s *Server) Close() {
	s.mu.Lock()
	srv, done := s.srv, s.done
	s.srv, s.done = nil, nil
	for ch := range s.subs {
		close(ch)
		delete(s.subs, ch)
	}
	s.logGen++
	s.logWake.Broadcast()
	s.mu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
		_ = srv.Close()
		// Wait for the accept loop: if it had not started yet it closes the
		// listener (which unlinks the socket path) only now, and that must
		// not happen after a following Listen created the path again.
		<-done
	}
	_ = os.Remove(s.socket)
}

// Socket returns the socket path.
func (s *Server) Socket() string { return s.socket }

// Violations returns the refused requests.
func (s *Server) Violations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.violations...)
}

// Requests returns every request seen ("METHOD /path").
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

// SetVersion sets the daemon's supported API range.
func (s *Server) SetVersion(api, min string) {
	s.mu.Lock()
	s.apiVersion, s.minVersion = api, min
	s.mu.Unlock()
}

// Add adds or replaces a container (no event: it existed before).
func (s *Server) Add(c Container) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.ID == "" {
		c.ID = fakeID(c.Name)
	}
	if c.Status == "" {
		c.Status = "created"
	}
	if c.RestartPolicy == "" {
		c.RestartPolicy = "no"
	}
	if c.LogDriver == "" {
		c.LogDriver = "json-file"
	}
	if c.NetworkMode == "" {
		c.NetworkMode = "bridge"
	}
	if c.Created.IsZero() {
		c.Created = s.Now().Add(-48 * time.Hour)
	}
	if c.Status == "running" && c.Pid == 0 {
		s.nextPid++
		c.Pid = s.nextPid
	}
	if c.Status == "running" && c.StartedAt.IsZero() {
		c.StartedAt = s.Now().Add(-time.Hour)
	}
	cc := c
	s.containers[c.Name] = &cc
}

func fakeID(name string) string {
	h := uint64(1469598103934665603)
	for _, b := range []byte(name) {
		h = (h ^ uint64(b)) * 1099511628211
	}
	return fmt.Sprintf("%016x%016x%016x%016x", h, h*3, h*5, h*7)
}

// Get returns a copy of a container.
func (s *Server) Get(name string) (Container, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.containers[name]
	if !ok {
		return Container{}, false
	}
	return *c, true
}

// Names lists the containers.
func (s *Server) Names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for n := range s.containers {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Remove deletes a container (as `docker rm` would, outside the panel).
func (s *Server) Remove(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.containers[name]; ok {
		delete(s.containers, name)
		s.emitLocked(c, "destroy", nil)
	}
}

// Mutate changes a container outside the panel (as `docker` commands
// would) and emits action as an event.
func (s *Server) Mutate(name, action string, f func(c *Container)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.containers[name]
	if !ok {
		return fmt.Errorf("no container %s", name)
	}
	f(c)
	if c.Status == "running" && c.Pid == 0 {
		s.nextPid++
		c.Pid = s.nextPid
		c.StartedAt = s.Now()
	}
	if c.Status != "running" && c.Status != "paused" && c.Status != "restarting" {
		c.Pid = 0
	}
	s.emitLocked(c, action, nil)
	s.logWake.Broadcast()
	return nil
}

// Exit makes a running container exit with code (oom marks an OOM kill).
func (s *Server) Exit(name string, code int, oom bool) error {
	return s.Mutate(name, "die", func(c *Container) {
		c.Status, c.ExitCode, c.OOMKilled, c.FinishedAt, c.Pid = "exited", code, oom, s.Now(), 0
		if oom {
			s.emitLocked(c, "oom", nil)
		}
	})
}

// SetHealth flips the HEALTHCHECK status.
func (s *Server) SetHealth(name, health string) error {
	return s.Mutate(name, "health_status: "+health, func(c *Container) { c.Health = health })
}

// SetPolicy changes the restart policy as `docker update` would.
func (s *Server) SetPolicy(name, policy string) error {
	return s.Mutate(name, "update", func(c *Container) { c.RestartPolicy = policy })
}

// CrashTick advances a crash-looping container one step (running ->
// restarting with an exit, or restarting -> running again).
func (s *Server) CrashTick(name string) error {
	return s.Mutate(name, "restart", func(c *Container) {
		if c.Status == "running" {
			c.Status, c.ExitCode, c.FinishedAt, c.Pid = "restarting", 1, s.Now(), 0
			c.RestartCount++
			return
		}
		c.Status, c.Pid = "running", 0
	})
}

// Log appends a log line (stream 1 stdout, 2 stderr).
func (s *Server) Log(name string, stream byte, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.containers[name]; ok {
		c.logs = append(c.logs, logEntry{t: s.Now(), stream: stream, text: text})
		s.logWake.Broadcast()
	}
}

// LogAt appends a log line with an explicit time.
func (s *Server) LogAt(name string, at time.Time, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.containers[name]; ok {
		c.logs = append(c.logs, logEntry{t: at, stream: 1, text: text})
		s.logWake.Broadcast()
	}
}

// CutLogs ends every log follow stream (as a daemon restart would).
func (s *Server) CutLogs() {
	s.mu.Lock()
	s.logGen++
	s.logWake.Broadcast()
	s.mu.Unlock()
}

// DropEvents ends every event stream (the clients reconnect).
func (s *Server) DropEvents() {
	s.mu.Lock()
	for ch := range s.subs {
		close(ch)
		delete(s.subs, ch)
	}
	s.mu.Unlock()
}

// Create adds a new container as `docker create` / `docker run` would,
// with a create event (and a start event when it is running).
func (s *Server) Create(c Container) {
	s.Add(c)
	s.mu.Lock()
	defer s.mu.Unlock()
	nc := s.containers[c.Name]
	s.emitLocked(nc, "create", nil)
	if nc.Status == "running" {
		s.emitLocked(nc, "start", nil)
	}
}

// Rename renames a container as `docker rename` would (same id; a
// rename event carrying the old name).
func (s *Server) Rename(old, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.containers[old]
	if !ok {
		return fmt.Errorf("no container %s", old)
	}
	if _, taken := s.containers[name]; taken {
		return fmt.Errorf("container %s already exists", name)
	}
	delete(s.containers, old)
	c.Name = name
	s.containers[name] = c
	s.emitLocked(c, "rename", map[string]string{"oldName": "/" + old})
	return nil
}

// Emit sends an event for a container.
func (s *Server) Emit(name, action string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.containers[name]; ok {
		s.emitLocked(c, action, nil)
	}
}

func (s *Server) emitLocked(c *Container, action string, extra map[string]string) {
	now := s.Now()
	ev := Event{Type: "container", Action: action, Time: now.Unix(), TimeNano: now.UnixNano()}
	ev.Actor.ID = c.ID
	ev.Actor.Attributes = map[string]string{"name": c.Name, "image": c.Image}
	for k, v := range extra {
		ev.Actor.Attributes[k] = v
	}
	for ch := range s.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

// --- HTTP --------------------------------------------------------------------

var versioned = regexp.MustCompile(`^/v(\d+\.\d+)(/.*)$`)

func (s *Server) violation(w http.ResponseWriter, r *http.Request, why string) {
	msg := r.Method + " " + r.URL.Path + ": " + why
	s.mu.Lock()
	s.violations = append(s.violations, msg)
	cb := s.OnViolation
	s.mu.Unlock()
	if cb != nil {
		cb("fake docker refused " + msg)
	}
	writeErr(w, http.StatusForbidden, "fake docker: endpoint not allowed: "+why)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": msg})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, r.Method+" "+r.URL.Path)
	s.mu.Unlock()
	if r.Method == http.MethodGet && r.URL.Path == "/version" {
		s.mu.Lock()
		writeJSON(w, map[string]string{"Version": "29.3.0-fake", "ApiVersion": s.apiVersion, "MinAPIVersion": s.minVersion, "Os": "linux"})
		s.mu.Unlock()
		return
	}
	m := versioned.FindStringSubmatch(r.URL.Path)
	if m == nil {
		s.violation(w, r, "unversioned path")
		return
	}
	if m[1] != PinnedVersion {
		s.violation(w, r, "API version "+m[1]+" is not the pinned "+PinnedVersion)
		return
	}
	path := m[2]
	switch {
	case r.Method == http.MethodGet && path == "/containers/json":
		s.list(w)
	case r.Method == http.MethodGet && path == "/events":
		s.events(w, r)
	case strings.HasPrefix(path, "/containers/"):
		rest := strings.TrimPrefix(path, "/containers/")
		i := strings.LastIndexByte(rest, '/')
		if i < 0 {
			s.violation(w, r, "unknown container path")
			return
		}
		name, op := rest[:i], rest[i+1:]
		switch {
		case r.Method == http.MethodGet && op == "json":
			s.inspect(w, name)
		case r.Method == http.MethodPost && (op == "start" || op == "stop" || op == "restart"):
			s.control(w, r, name, op)
		case r.Method == http.MethodPost && op == "update":
			s.update(w, r, name)
		case r.Method == http.MethodGet && op == "logs":
			s.logsHandler(w, r, name)
		case r.Method == http.MethodGet && op == "stats":
			s.stats(w, r, name)
		default:
			s.violation(w, r, "not in the allowlist")
		}
	default:
		s.violation(w, r, "not in the allowlist")
	}
}

func (s *Server) find(name string) *Container {
	if c, ok := s.containers[strings.TrimPrefix(name, "/")]; ok {
		return c
	}
	for _, c := range s.containers {
		if len(name) >= 12 && strings.HasPrefix(c.ID, name) {
			return c
		}
	}
	return nil
}

func ts(t time.Time) string {
	if t.IsZero() {
		return "0001-01-01T00:00:00Z"
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func (s *Server) list(w http.ResponseWriter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	for _, n := range sortedKeys(s.containers) {
		c := s.containers[n]
		out = append(out, map[string]any{"Id": c.ID, "Names": []string{"/" + c.Name}, "Image": c.Image, "State": c.Status,
			"Status": c.Status, "Labels": map[string]string{}, "Command": strings.Join(c.Cmd, " ")})
	}
	writeJSON(w, out)
}

func sortedKeys(m map[string]*Container) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// inspect returns a full document, secrets included, like the real one.
func (s *Server) inspect(w http.ResponseWriter, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.find(name)
	if c == nil {
		writeErr(w, http.StatusNotFound, "No such container: "+name)
		return
	}
	state := map[string]any{"Status": c.Status, "Running": c.Status == "running" || c.Status == "paused",
		"Paused": c.Status == "paused", "Restarting": c.Status == "restarting", "OOMKilled": c.OOMKilled,
		"Dead": c.Status == "dead", "Pid": c.Pid, "ExitCode": c.ExitCode, "Error": "",
		"StartedAt": ts(c.StartedAt), "FinishedAt": ts(c.FinishedAt)}
	if c.Health != "" {
		state["Health"] = map[string]any{"Status": c.Health, "FailingStreak": 0, "Log": []any{}}
	}
	ports := map[string]any{}
	for cp, hp := range c.Ports {
		ports[cp] = []map[string]string{{"HostIp": "0.0.0.0", "HostPort": hp}}
	}
	path, args := "", []string{}
	if len(c.Cmd) > 0 {
		path, args = c.Cmd[0], c.Cmd[1:]
	}
	doc := map[string]any{
		"Id": c.ID, "Name": "/" + c.Name, "Created": ts(c.Created), "RestartCount": c.RestartCount,
		"Path": path, "Args": args, "Image": "sha256:" + c.ID, "State": state,
		"Config": map[string]any{"Image": c.Image, "Tty": c.Tty, "Env": c.Env, "Cmd": c.Cmd, "Labels": map[string]string{}},
		"HostConfig": map[string]any{
			"RestartPolicy": map[string]any{"Name": c.RestartPolicy, "MaximumRetryCount": c.MaxRetry},
			"NetworkMode":   c.NetworkMode,
			"LogConfig":     map[string]any{"Type": c.LogDriver, "Config": map[string]string{}},
			"Binds":         []string{c.MountSource + ":/data"},
		},
		"Mounts":          []map[string]string{{"Type": "bind", "Source": c.MountSource, "Destination": "/data"}},
		"NetworkSettings": map[string]any{"Ports": ports},
	}
	writeJSON(w, doc)
}

func (s *Server) control(w http.ResponseWriter, r *http.Request, name, op string) {
	if t := r.URL.Query().Get("t"); t != "" {
		if _, err := strconv.Atoi(t); err != nil {
			writeErr(w, http.StatusBadRequest, "bad t")
			return
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.find(name)
	if c == nil {
		writeErr(w, http.StatusNotFound, "No such container: "+name)
		return
	}
	now := s.Now()
	start := func() {
		s.nextPid++
		c.Status, c.Pid, c.StartedAt, c.OOMKilled = "running", s.nextPid, now, false
	}
	switch op {
	case "start":
		switch c.Status {
		case "running":
			w.WriteHeader(http.StatusNotModified)
			return
		case "paused":
			writeErr(w, http.StatusConflict, "cannot start a paused container, try unpause instead")
			return
		}
		start()
		s.emitLocked(c, "start", nil)
	case "stop":
		if c.Status != "running" && c.Status != "paused" && c.Status != "restarting" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		c.Status, c.ExitCode, c.Pid, c.FinishedAt = "exited", 0, 0, now
		s.emitLocked(c, "die", nil)
		s.emitLocked(c, "stop", nil)
	case "restart":
		start()
		s.emitLocked(c, "restart", nil)
	}
	s.logWake.Broadcast()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) update(w http.ResponseWriter, r *http.Request, name string) {
	var body map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad body")
		return
	}
	for k := range body {
		if k != "RestartPolicy" {
			s.violation(w, r, "update of "+k+" (only RestartPolicy is allowed)")
			return
		}
	}
	var rp struct {
		Name              string
		MaximumRetryCount int
	}
	if err := json.Unmarshal(body["RestartPolicy"], &rp); err != nil {
		writeErr(w, http.StatusBadRequest, "bad RestartPolicy")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.find(name)
	if c == nil {
		writeErr(w, http.StatusNotFound, "No such container: "+name)
		return
	}
	c.RestartPolicy, c.MaxRetry = rp.Name, rp.MaximumRetryCount
	s.emitLocked(c, "update", nil)
	writeJSON(w, map[string]any{"Warnings": []string{}})
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request, name string) {
	if r.URL.Query().Get("stream") != "false" && r.URL.Query().Get("stream") != "0" {
		writeErr(w, http.StatusBadRequest, "fake docker: only one-shot stats are served")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.find(name)
	if c == nil {
		writeErr(w, http.StatusNotFound, "No such container: "+name)
		return
	}
	running := c.Status == "running"
	if running {
		c.cpu += 200_000_000 // 0.2 s of CPU per sample
	}
	s.sysCPU += 4_000_000_000 // 4 cores x 1 s
	mem, pids := uint64(0), 0
	if running {
		mem, pids = 140<<20, 7
	}
	writeJSON(w, map[string]any{
		"read":         ts(s.Now()),
		"cpu_stats":    map[string]any{"cpu_usage": map[string]any{"total_usage": c.cpu}, "system_cpu_usage": s.sysCPU, "online_cpus": 4},
		"memory_stats": map[string]any{"usage": mem, "stats": map[string]uint64{"inactive_file": 20 << 20}},
		"pids_stats":   map[string]any{"current": pids},
	})
}

func (s *Server) logsHandler(w http.ResponseWriter, r *http.Request, name string) {
	q := r.URL.Query()
	s.mu.Lock()
	c := s.find(name)
	if c == nil {
		s.mu.Unlock()
		writeErr(w, http.StatusNotFound, "No such container: "+name)
		return
	}
	switch c.LogDriver {
	case "json-file", "local", "journald":
	default:
		s.mu.Unlock()
		writeErr(w, http.StatusNotImplemented, "configured logging driver does not support reading")
		return
	}
	tty, gen := c.Tty, s.logGen
	entries := append([]logEntry(nil), c.logs...)
	s.mu.Unlock()

	var since time.Time
	if v := q.Get("since"); v != "" {
		sec, frac, _ := strings.Cut(v, ".")
		si, _ := strconv.ParseInt(sec, 10, 64)
		ns := int64(0)
		if frac != "" {
			frac = (frac + "000000000")[:9]
			ns, _ = strconv.ParseInt(frac, 10, 64)
		}
		since = time.Unix(si, ns)
	}
	var sel []logEntry
	for _, e := range entries {
		if since.IsZero() || !e.t.Before(since) {
			sel = append(sel, e)
		}
	}
	if t := q.Get("tail"); t != "" && t != "all" {
		n, _ := strconv.Atoi(t)
		if n < len(sel) {
			sel = sel[len(sel)-n:]
		}
	}
	w.Header().Set("Content-Type", "application/vnd.docker.multiplexed-stream")
	w.WriteHeader(http.StatusOK)
	write := func(e logEntry) error {
		line := e.text + "\n"
		if q.Get("timestamps") == "1" || q.Get("timestamps") == "true" {
			line = e.t.UTC().Format(time.RFC3339Nano) + " " + line
		}
		if tty {
			_, err := w.Write([]byte(line))
			return err
		}
		var hdr [8]byte
		hdr[0] = e.stream
		binary.BigEndian.PutUint32(hdr[4:], uint32(len(line)))
		if _, err := w.Write(hdr[:]); err != nil {
			return err
		}
		_, err := w.Write([]byte(line))
		return err
	}
	for _, e := range sel {
		if write(e) != nil {
			return
		}
	}
	flush(w)
	if q.Get("follow") != "1" && q.Get("follow") != "true" {
		return
	}
	sent := len(entries)
	done := r.Context().Done()
	go func() {
		<-done
		s.mu.Lock()
		s.logWake.Broadcast()
		s.mu.Unlock()
	}()
	for {
		s.mu.Lock()
		for {
			cur := s.find(name)
			if r.Context().Err() != nil || s.logGen != gen || cur == nil || len(cur.logs) > sent {
				break
			}
			s.logWake.Wait()
		}
		cur := s.find(name)
		if r.Context().Err() != nil || s.logGen != gen || cur == nil {
			s.mu.Unlock()
			return
		}
		more := append([]logEntry(nil), cur.logs[sent:]...)
		sent = len(cur.logs)
		s.mu.Unlock()
		for _, e := range more {
			if write(e) != nil {
				return
			}
		}
		flush(w)
	}
}

func flush(w http.ResponseWriter) {
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	ch := make(chan Event, 256)
	s.mu.Lock()
	if s.srv == nil {
		s.mu.Unlock()
		writeErr(w, http.StatusServiceUnavailable, "daemon closing")
		return
	}
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if _, ok := s.subs[ch]; ok {
			delete(s.subs, ch)
			close(ch)
		}
		s.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	flush(w)
	enc := json.NewEncoder(w)
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if enc.Encode(ev) != nil {
				return
			}
			flush(w)
		}
	}
}

// ErrNoContainer is returned by control helpers for unknown names.
var ErrNoContainer = errors.New("no such container")
