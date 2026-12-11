package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/auth"
	"github.com/Aimang2002/elysian/internal/client"
	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/store/sqlite"
)

// TestCLIEndToEnd drives the real binary: admin init, serve on an
// ephemeral loopback port, apply, start, status, logs, the SSE stream,
// stop, token scopes and delete.
func TestCLIEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("end-to-end test")
	}
	bin := buildElysian(t)
	home := t.TempDir()
	t.Cleanup(func() { killRecordedAll(home) })
	noRealDocker(t, home)
	env := append(os.Environ(), "ELYSIAN_HOME="+home, "ELYSIAN_LISTEN=127.0.0.1:0", "ELYSIAN_SERVER=", "ELYSIAN_TOKEN=", forbidDocker, forbidSystemd)
	env = append(env, "HEARTH_HOME=", "HEARTH_LISTEN=", "HEARTH_SERVER=", "HEARTH_TOKEN=", "OPS_HOME=", "OPS_LISTEN=", "OPS_SERVER=", "OPS_TOKEN=") // no fallback from the caller's environment
	elysian := func(stdin string, args ...string) (string, error) {
		cmd := exec.Command(bin, args...)
		cmd.Env = env
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// SPEC-0013 B6: by default no token at all (the CLI uses the socket).
	bare := t.TempDir()
	cmd0 := exec.Command(bin, "admin", "init")
	cmd0.Env = append(append([]string(nil), env...), "ELYSIAN_HOME="+bare)
	cmd0.Stdin = strings.NewReader("a long admin password\n")
	if raw, err := cmd0.CombinedOutput(); err != nil || !strings.Contains(string(raw), "no CLI token created") {
		t.Fatalf("admin init without a token: %v\n%s", err, raw)
	}
	if _, err := os.Stat(filepath.Join(bare, "cli-token")); !os.IsNotExist(err) {
		t.Fatalf("admin init created a cli-token: %v", err)
	}
	if toks := initTokens(t, bare); len(toks) != 0 {
		t.Fatalf("admin init created tokens: %+v", toks)
	}

	out, err := elysian("a long admin password\n", "admin", "init", "--cli-token")
	if err != nil {
		t.Fatalf("admin init: %v\n%s", err, out)
	}
	if strings.Contains(out, "a long admin password") {
		t.Fatal("password echoed")
	}
	fi, err := os.Stat(filepath.Join(home, "cli-token"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("cli-token: %v %v", fi, err)
	}
	// The fallback token is not an admin token and expires in 90 days.
	toks := initTokens(t, home)
	if len(toks) != 1 || toks[0].Template != core.TemplateOperate ||
		toks[0].ExpiresAt.Sub(time.Now()) < 89*24*time.Hour || toks[0].ExpiresAt.Sub(time.Now()) > 90*24*time.Hour {
		t.Fatalf("cli token %+v", toks)
	}
	if out, err := elysian("another long password\n", "admin", "init"); err == nil {
		t.Fatalf("second init succeeded: %s", out)
	}
	if out, err := elysian("short\n", "admin", "passwd"); err == nil || !strings.Contains(out, "at least") {
		t.Fatalf("weak passwd accepted: %s", out)
	}

	m := startManager(t, bin, home, "serve")
	m.waitLog(t, "http listening")
	fixture, _ := filepath.Abs("../../testdata/fixtures/service.sh")
	unitFile := filepath.Join(t.TempDir(), "svc.yaml")
	_ = os.WriteFile(unitFile, []byte(fmt.Sprintf("apiVersion: ops/v1\nkind: Unit\nmetadata: {name: svc, group: demo}\nspec:\n  provider: process\n  enabled: false\n  process:\n    command: [/bin/sh, %s]\n    stop: {timeout: 2s}\n", fixture)), 0o644)

	if out, err := elysian("", "apply", "-f", unitFile, "--reason", "e2e"); err != nil || !strings.Contains(out, "svc: created") || !strings.Contains(out, "succeeded") {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	waitFor(t, "unit listed", func() bool { out, _ := elysian("", "status"); return strings.Contains(out, "svc") })

	// The CLI talks over the local socket (mode 0600) and needs no token.
	sock := filepath.Join(home, "run", "elysian.sock")
	if fi, err := os.Stat(sock); err != nil || fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket: %v %v", fi, err)
	}
	if err := os.Rename(filepath.Join(home, "cli-token"), filepath.Join(home, "cli-token.away")); err != nil {
		t.Fatal(err)
	}
	if out, err := elysian("", "status"); err != nil || !strings.Contains(out, "svc") {
		t.Fatalf("status over the socket without cli-token: %v %s", err, out)
	}
	// SPEC-0011: only the old OPS_HOME set still works and says once that
	// it is deprecated; with both set, ELYSIAN_HOME wins.
	oldEnv := func(extra ...string) []string {
		var e []string
		for _, kv := range env {
			if !strings.HasPrefix(kv, "ELYSIAN_HOME=") && !strings.HasPrefix(kv, "OPS_HOME=") {
				e = append(e, kv)
			}
		}
		return append(e, extra...)
	}
	cmd := exec.Command(bin, "status")
	cmd.Env = oldEnv("OPS_HOME=" + home)
	raw, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(raw), "svc") || strings.Count(string(raw), "deprecated environment variable") != 1 ||
		!strings.Contains(string(raw), "old=OPS_HOME new=ELYSIAN_HOME") {
		t.Fatalf("status with only OPS_HOME: %v\n%s", err, raw)
	}
	cmd = exec.Command(bin, "status")
	cmd.Env = oldEnv("ELYSIAN_HOME="+home, "OPS_HOME="+t.TempDir())
	raw, err = cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(raw), "svc") || strings.Contains(string(raw), "deprecated") {
		t.Fatalf("status with ELYSIAN_HOME and OPS_HOME: %v\n%s", err, raw)
	}
	// A manager from before the rename listens on run/ops.sock: the CLI
	// falls back to it when run/elysian.sock is missing.
	legacySock := filepath.Join(home, "run", "ops.sock")
	if err := os.Rename(sock, legacySock); err != nil {
		t.Fatal(err)
	}
	out2, err := elysian("", "status")
	if err := os.Rename(legacySock, sock); err != nil {
		t.Fatal(err)
	}
	if err != nil || !strings.Contains(out2, "svc") {
		t.Fatalf("status over run/ops.sock without cli-token: %v %s", err, out2)
	}
	if err := os.Rename(filepath.Join(home, "cli-token.away"), filepath.Join(home, "cli-token")); err != nil {
		t.Fatal(err)
	}

	// Watch the event stream with the local token while starting.
	token, _ := os.ReadFile(filepath.Join(home, "cli-token"))
	addr, _ := os.ReadFile(filepath.Join(home, "run", "http.addr"))
	cl := client.New(strings.TrimSpace(string(addr)), strings.TrimSpace(string(token)))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	phases := make(chan string, 100)
	go func() {
		_ = cl.Stream(ctx, "/events/stream?unit=local/process/svc&type=unit.phase_changed", func(ev, data string) error {
			var e struct {
				Data map[string]any `json:"data"`
			}
			_ = json.Unmarshal([]byte(data), &e)
			phases <- fmt.Sprint(e.Data["to"])
			return nil
		})
	}()
	time.Sleep(300 * time.Millisecond)

	if out, err := elysian("", "start", "svc", "--reason", "e2e start"); err != nil || !strings.Contains(out, "succeeded") {
		t.Fatalf("start: %v\n%s", err, out)
	}
	waitPhase(t, phases, "running")
	out, _ = elysian("", "status")
	if !strings.Contains(out, "running") {
		t.Fatalf("status:\n%s", out)
	}
	waitFor(t, "log output", func() bool { out, _ := elysian("", "logs", "-n", "20", "svc"); return strings.Contains(out, "tick") })

	// A read-only token cannot change anything.
	secret, err := elysian("", "token", "create", "--name", "viewer", "--scope", "read")
	if err != nil {
		t.Fatalf("token create: %v %s", err, secret)
	}
	lines := strings.Split(strings.TrimSpace(secret), "\n")
	ro := lines[len(lines)-1]
	cmd = exec.Command(bin, "stop", "svc")
	cmd.Env = append(env, "ELYSIAN_TOKEN="+ro)
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "forbidden") {
		t.Fatalf("read-only stop: %v %s", err, out)
	}

	if out, err := elysian("", "stop", "svc", "--reason", "e2e stop"); err != nil || !strings.Contains(out, "succeeded") {
		t.Fatalf("stop: %v\n%s", err, out)
	}
	waitPhase(t, phases, "stopped")
	if out, err := elysian("", "start", "@demo", "--dry-run"); err != nil || !strings.Contains(out, "dry run") {
		t.Fatalf("dry-run batch: %v %s", err, out)
	}
	if out, err := elysian("", "delete", "svc", "--reason", "e2e cleanup"); err != nil || !strings.Contains(out, "succeeded") {
		t.Fatalf("delete: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(home, "units.d", "svc.yaml")); !os.IsNotExist(err) {
		t.Fatal("spec still on disk")
	}
	if err := m.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := m.cmd.Wait(); err != nil {
		t.Fatalf("manager exit: %v\n%s", err, m.log())
	}
	if _, err := os.Stat(filepath.Join(home, "run", "http.addr")); !os.IsNotExist(err) {
		t.Fatal("http.addr not removed on shutdown")
	}
}

func waitPhase(t *testing.T, ch <-chan string, want string) {
	t.Helper()
	deadline := time.After(15 * time.Second)
	for {
		select {
		case p := <-ch:
			if p == want {
				return
			}
		case <-deadline:
			t.Fatalf("SSE never delivered phase %s", want)
		}
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func killRecordedAll(home string) {
	entries, _ := os.ReadDir(filepath.Join(home, "run"))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			killRecordedName(home, strings.TrimSuffix(e.Name(), ".json"))
		}
	}
}

// initTokens lists the tokens in a runtime directory's database (no
// manager running).
func initTokens(t *testing.T, home string) []core.Token {
	t.Helper()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(home, "data", "ops.db"), core.SystemClock{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc, err := auth.New(auth.Options{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	toks, err := svc.ListTokens(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return toks
}
