package main

import (
	"strings"
	"testing"

	"github.com/Aimang2002/operations/internal/provider/docker/dockertest"
)

func TestControlCommands(t *testing.T) {
	s := dockertest.Start(t)
	dockertest.Seed(s)
	d := &daemon{s: s, seed: map[string]dockertest.Container{}, crash: map[string]bool{}}
	for _, n := range s.Names() {
		c, _ := s.Get(n)
		d.seed[n] = c
	}
	steps := []struct {
		cmd  string
		args []string
		chk  func() bool
	}{
		{"health", []string{"demo-docker-health", "unhealthy"}, func() bool { c, _ := s.Get("demo-docker-health"); return c.Health == "unhealthy" }},
		{"exit", []string{"demo-docker-worker", "3"}, func() bool { c, _ := s.Get("demo-docker-worker"); return c.Status == "exited" && c.ExitCode == 3 }},
		{"start", []string{"demo-docker-worker"}, func() bool { c, _ := s.Get("demo-docker-worker"); return c.Status == "running" && c.Pid > 0 }},
		{"oom", []string{"demo-docker-worker"}, func() bool { c, _ := s.Get("demo-docker-worker"); return c.OOMKilled && c.ExitCode == 137 }},
		{"policy", []string{"demo-docker-web", "no"}, func() bool { c, _ := s.Get("demo-docker-web"); return c.RestartPolicy == "no" }},
		{"pause", []string{"demo-docker-web"}, func() bool { c, _ := s.Get("demo-docker-web"); return c.Status == "paused" }},
		{"unpause", []string{"demo-docker-web"}, func() bool { c, _ := s.Get("demo-docker-web"); return c.Status == "running" }},
		{"remove", []string{"demo-docker-tty"}, func() bool { _, ok := s.Get("demo-docker-tty"); return !ok }},
		{"restore", []string{"demo-docker-tty"}, func() bool { _, ok := s.Get("demo-docker-tty"); return ok }},
		{"crashloop", []string{"demo-docker-web", "on"}, func() bool { return d.crash["demo-docker-web"] }},
		{"stop", []string{"demo-docker-web"}, func() bool {
			c, _ := s.Get("demo-docker-web")
			return c.Status == "exited" && !d.crash["demo-docker-web"]
		}},
		{"cut-logs", nil, func() bool { return true }},
		{"drop-events", nil, func() bool { return true }},
		{"version", []string{"1.60", "1.50"}, func() bool { return true }},
	}
	for _, st := range steps {
		if _, err := d.run(st.cmd, st.args); err != nil {
			t.Fatalf("%s %v: %v", st.cmd, st.args, err)
		}
		if !st.chk() {
			t.Fatalf("%s %v had no effect", st.cmd, st.args)
		}
	}
	out, err := d.run("list", nil)
	if err != nil || !strings.Contains(out, "demo-docker-web") {
		t.Fatalf("list %q %v", out, err)
	}
	if _, err := d.run("bogus", nil); err == nil {
		t.Fatal("unknown command accepted")
	}
}
