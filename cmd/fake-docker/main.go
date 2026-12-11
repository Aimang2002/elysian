// Command fake-docker serves a fake Docker daemon for development: the
// Engine API subset the docker provider uses, on a unix socket, with a
// seeded set of demo containers and a control socket to change their
// state at runtime. It never talks to a real Docker daemon.
//
//	fake-docker serve [-socket .dev/docker.sock] [-control .dev/fake-docker.ctl] [-no-seed]
//	fake-docker ctl [-control .dev/fake-docker.ctl] <command> [args...]
//
// Control commands (see docs/guides/development.md):
//
//	list                         containers and their state
//	health NAME STATUS           healthy | unhealthy | starting | none
//	exit NAME CODE               the container exits with CODE
//	oom NAME                     the container is OOM-killed (exit 137)
//	start NAME                   the container starts (outside the panel)
//	stop NAME                    the container stops (outside the panel)
//	pause NAME / unpause NAME    pause or resume
//	policy NAME POLICY           no | always | unless-stopped | on-failure
//	remove NAME                  the container is removed (docker rm)
//	restore NAME                 a removed seed container comes back
//	crashloop NAME on|off        keep restarting (restart count rises)
//	log NAME TEXT...             append a log line
//	cut-logs                     end every log follow stream
//	drop-events                  end every event stream
//	version API MIN              set the supported API range
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Aimang2002/elysian/internal/provider/docker/dockertest"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "serve":
		os.Exit(serve(os.Args[2:]))
	case "ctl":
		os.Exit(ctl(os.Args[2:]))
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: fake-docker serve [-socket S] [-control C] [-no-seed] | fake-docker ctl [-control C] <command> [args]")
	fmt.Fprintln(os.Stderr, "commands: list, health, exit, oom, start, stop, pause, unpause, policy, remove, restore, create NAME [--policy P] [--state running|exited|created] [--image I], rename OLD NEW, down, up, crashloop, log, cut-logs, drop-events, version")
	os.Exit(2)
}

type daemon struct {
	s      *dockertest.Server
	mu     sync.Mutex
	seed   map[string]dockertest.Container
	crash  map[string]bool
	ticker *time.Ticker
}

func serve(args []string) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	socket := fs.String("socket", ".dev/docker.sock", "fake daemon socket")
	control := fs.String("control", ".dev/fake-docker.ctl", "control socket")
	noSeed := fs.Bool("no-seed", false, "start without the demo containers")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	s, err := dockertest.New(*socket)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake-docker:", err)
		return 1
	}
	s.OnViolation = func(msg string) { fmt.Fprintln(os.Stderr, "VIOLATION:", msg) }
	d := &daemon{s: s, seed: map[string]dockertest.Container{}, crash: map[string]bool{}}
	if !*noSeed {
		dockertest.Seed(s)
		for _, n := range s.Names() {
			c, _ := s.Get(n)
			d.seed[n] = c
		}
		d.crash["demo-docker-crashy"] = true
	}
	_ = os.Remove(*control)
	ln, err := net.Listen("unix", *control)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake-docker:", err)
		return 1
	}
	srv := &http.Server{Handler: http.HandlerFunc(d.handle), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	go d.tick()
	fmt.Printf("fake-docker: daemon on %s, control on %s, %d containers\n", *socket, *control, len(s.Names()))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	_ = srv.Close()
	s.Close()
	_ = os.Remove(*control)
	return 0
}

// tick drives crash loops and writes a log line to running containers.
func (d *daemon) tick() {
	t := time.NewTicker(3 * time.Second)
	n := 0
	for range t.C {
		n++
		d.mu.Lock()
		var loops []string
		for name, on := range d.crash {
			if on {
				loops = append(loops, name)
			}
		}
		d.mu.Unlock()
		for _, name := range loops {
			_ = d.s.CrashTick(name)
		}
		for _, name := range d.s.Names() {
			if c, ok := d.s.Get(name); ok && c.Status == "running" {
				d.s.Log(name, 1, fmt.Sprintf("%s tick %d", name, n))
			}
		}
	}
}

func (d *daemon) handle(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Cmd  string   `json:"cmd"`
		Args []string `json:"args"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	out, err := d.run(req.Cmd, req.Args)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	_, _ = io.WriteString(w, out)
}

func (d *daemon) run(cmd string, a []string) (string, error) {
	need := func(n int) error {
		if len(a) < n {
			return fmt.Errorf("%s needs %d argument(s)", cmd, n)
		}
		return nil
	}
	s := d.s
	switch cmd {
	case "list":
		var b strings.Builder
		names := s.Names()
		sort.Strings(names)
		for _, n := range names {
			c, _ := s.Get(n)
			fmt.Fprintf(&b, "%-22s %-10s exit=%-3d restarts=%-3d policy=%-15s health=%-9s log=%s tty=%v\n",
				n, c.Status, c.ExitCode, c.RestartCount, c.RestartPolicy, c.Health, c.LogDriver, c.Tty)
		}
		return b.String(), nil
	case "health":
		if err := need(2); err != nil {
			return "", err
		}
		h := a[1]
		if h == "none" {
			h = ""
		}
		return "ok\n", s.SetHealth(a[0], h)
	case "exit":
		if err := need(2); err != nil {
			return "", err
		}
		code, err := strconv.Atoi(a[1])
		if err != nil {
			return "", err
		}
		d.setCrash(a[0], false)
		return "ok\n", s.Exit(a[0], code, false)
	case "oom":
		if err := need(1); err != nil {
			return "", err
		}
		d.setCrash(a[0], false)
		return "ok\n", s.Exit(a[0], 137, true)
	case "start":
		if err := need(1); err != nil {
			return "", err
		}
		return "ok\n", s.Mutate(a[0], "start", func(c *dockertest.Container) { c.Status, c.Pid, c.OOMKilled = "running", 0, false })
	case "stop":
		if err := need(1); err != nil {
			return "", err
		}
		d.setCrash(a[0], false)
		return "ok\n", s.Exit(a[0], 0, false)
	case "pause":
		if err := need(1); err != nil {
			return "", err
		}
		return "ok\n", s.Mutate(a[0], "pause", func(c *dockertest.Container) { c.Status = "paused" })
	case "unpause":
		if err := need(1); err != nil {
			return "", err
		}
		return "ok\n", s.Mutate(a[0], "unpause", func(c *dockertest.Container) { c.Status = "running" })
	case "policy":
		if err := need(2); err != nil {
			return "", err
		}
		return "ok\n", s.SetPolicy(a[0], a[1])
	case "remove":
		if err := need(1); err != nil {
			return "", err
		}
		d.setCrash(a[0], false)
		s.Remove(a[0])
		return "ok\n", nil
	case "restore":
		if err := need(1); err != nil {
			return "", err
		}
		c, ok := d.seed[a[0]]
		if !ok {
			return "", fmt.Errorf("%s is not a seed container", a[0])
		}
		s.Add(c)
		s.Emit(a[0], "create")
		return "ok\n", nil
	case "create":
		if err := need(1); err != nil {
			return "", err
		}
		if _, exists := s.Get(a[0]); exists {
			return "", fmt.Errorf("container %s already exists", a[0])
		}
		c := dockertest.Container{Name: a[0], Image: "fake/new:1", Status: "running", RestartPolicy: "no",
			Env: []string{"ELYSIAN_FAKE_SECRET=" + dockertest.Secret}, Cmd: []string{"/app/" + a[0], "--token=" + dockertest.Secret}}
		for i := 1; i+1 < len(a); i += 2 {
			switch a[i] {
			case "--policy":
				c.RestartPolicy = a[i+1]
			case "--state":
				c.Status = a[i+1]
			case "--image":
				c.Image = a[i+1]
			default:
				return "", fmt.Errorf("create: unknown option %s (use --policy, --state, --image)", a[i])
			}
		}
		if len(a)%2 == 0 {
			return "", fmt.Errorf("create: option %s needs a value", a[len(a)-1])
		}
		switch c.Status {
		case "running", "exited", "created":
		default:
			return "", fmt.Errorf("create: --state must be running, exited or created")
		}
		s.Create(c)
		return "ok\n", nil
	case "rename":
		if err := need(2); err != nil {
			return "", err
		}
		d.mu.Lock()
		if d.crash[a[0]] {
			delete(d.crash, a[0])
			d.crash[a[1]] = true
		}
		d.mu.Unlock()
		return "ok\n", s.Rename(a[0], a[1])
	case "down":
		s.Close()
		return "ok\n", nil
	case "up":
		return "ok\n", s.Listen()
	case "crashloop":
		if err := need(2); err != nil {
			return "", err
		}
		d.setCrash(a[0], a[1] == "on")
		return "ok\n", nil
	case "log":
		if err := need(2); err != nil {
			return "", err
		}
		s.Log(a[0], 1, strings.Join(a[1:], " "))
		return "ok\n", nil
	case "cut-logs":
		s.CutLogs()
		return "ok\n", nil
	case "drop-events":
		s.DropEvents()
		return "ok\n", nil
	case "version":
		if err := need(2); err != nil {
			return "", err
		}
		s.SetVersion(a[0], a[1])
		return "ok\n", nil
	}
	return "", fmt.Errorf("unknown command %q", cmd)
}

func (d *daemon) setCrash(name string, on bool) {
	d.mu.Lock()
	d.crash[name] = on
	d.mu.Unlock()
}

func ctl(args []string) int {
	fs := flag.NewFlagSet("ctl", flag.ContinueOnError)
	control := fs.String("control", ".dev/fake-docker.ctl", "control socket")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		usage()
	}
	hc := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var dd net.Dialer
		return dd.DialContext(ctx, "unix", *control)
	}}}
	body, _ := json.Marshal(map[string]any{"cmd": fs.Arg(0), "args": fs.Args()[1:]})
	resp, err := hc.Post("http://fake-docker/ctl", "application/json", bytes.NewReader(body))
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake-docker ctl:", err)
		return 1
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		fmt.Fprint(os.Stderr, "fake-docker ctl: ", string(out))
		return 1
	}
	fmt.Print(string(out))
	return 0
}
