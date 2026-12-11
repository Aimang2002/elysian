package dockertest

import (
	"path/filepath"
	"testing"
	"time"
)

// Start runs a fake daemon on a socket in t.TempDir(). Any request outside
// the allowlist fails the test.
func Start(t testing.TB) *Server {
	t.Helper()
	// Unix socket paths are short; t.TempDir() can be long.
	dir := t.TempDir()
	s, err := New(filepath.Join(dir, "d.sock"))
	if err != nil {
		t.Fatal(err)
	}
	s.OnViolation = func(msg string) { t.Errorf("%s", msg) }
	t.Cleanup(s.Close)
	return s
}

// secretEnv is what every seeded container carries in its environment;
// the provider must never surface it.
func secretEnv() []string {
	return []string{"PATH=/usr/local/bin:/usr/bin", "ELYSIAN_FAKE_SECRET=" + Secret, "API_TOKEN=" + Secret}
}

func secretCmd(bin string) []string { return []string{bin, "--token=" + Secret} }

// Seed adds the development set of containers (names demo-docker-*).
// demo-docker-gone is deliberately absent (a unit can reference it).
func Seed(s *Server) {
	now := s.Now()
	add := func(c Container) {
		c.Env, c.MountSource = secretEnv(), "/srv/"+c.Name+"/"+Secret
		if c.Cmd == nil {
			c.Cmd = secretCmd("/app/" + c.Name)
		}
		s.Add(c)
		s.LogAt(c.Name, now.Add(-2*time.Minute), c.Name+" started")
		s.LogAt(c.Name, now.Add(-time.Minute), c.Name+" ready")
	}
	add(Container{Name: "demo-docker-web", Image: "nginx:alpine", Status: "running", RestartPolicy: "unless-stopped",
		Ports: map[string]string{"80/tcp": "18080"}})
	add(Container{Name: "demo-docker-worker", Image: "debian:trixie-slim", Status: "running", RestartPolicy: "no"})
	add(Container{Name: "demo-docker-health", Image: "fake/healthy-app:1", Status: "running", RestartPolicy: "unless-stopped", Health: "healthy"})
	add(Container{Name: "demo-docker-crashy", Image: "fake/crashy:1", Status: "restarting", RestartPolicy: "always", ExitCode: 1, RestartCount: 3,
		FinishedAt: now.Add(-5 * time.Second)})
	add(Container{Name: "demo-docker-done", Image: "fake/job:1", Status: "exited", ExitCode: 0, RestartPolicy: "no",
		StartedAt: now.Add(-3 * time.Hour), FinishedAt: now.Add(-2 * time.Hour)})
	add(Container{Name: "demo-docker-killed", Image: "fake/app:1", Status: "exited", ExitCode: 137, RestartPolicy: "no",
		StartedAt: now.Add(-3 * time.Hour), FinishedAt: now.Add(-time.Hour)})
	add(Container{Name: "demo-docker-oom", Image: "fake/hungry:1", Status: "exited", ExitCode: 137, OOMKilled: true, RestartPolicy: "on-failure", MaxRetry: 3,
		StartedAt: now.Add(-2 * time.Hour), FinishedAt: now.Add(-90 * time.Minute)})
	add(Container{Name: "demo-docker-paused", Image: "fake/app:1", Status: "paused", RestartPolicy: "unless-stopped"})
	add(Container{Name: "demo-docker-nolog", Image: "fake/quiet:1", Status: "running", RestartPolicy: "unless-stopped", LogDriver: "none"})
	add(Container{Name: "demo-docker-tty", Image: "fake/tty:1", Status: "running", RestartPolicy: "unless-stopped", Tty: true})
	// Two containers no demo unit references, so the inbox is not empty:
	// a running one and an exited one whose name has an upper-case letter
	// (adopting it defaults to the lower-case name).
	add(Container{Name: "inbox-cache", Image: "redis:7-alpine", Status: "running", RestartPolicy: "unless-stopped",
		Ports: map[string]string{"6379/tcp": "16379"}})
	add(Container{Name: "Inbox-Backup", Image: "fake/backup:2", Status: "exited", ExitCode: 0, RestartPolicy: "no",
		StartedAt: now.Add(-26 * time.Hour), FinishedAt: now.Add(-25 * time.Hour)})
}
