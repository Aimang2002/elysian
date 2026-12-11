package process

import (
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

func raw(process map[string]any) core.RawSpec {
	return core.RawSpec{ID: core.UnitID{Node: "local", Provider: "process", Name: "t"}, Config: map[string]any{"process": process}}
}

func TestDecodeDefaults(t *testing.T) {
	s, v := decodeSpec(raw(map[string]any{"command": []any{"sleep", 10}}))
	if err := v.Err(); err != nil {
		t.Fatal(err)
	}
	want := Spec{
		Type: TypeDaemon, Command: []string{"sleep", "10"}, Runner: "native",
		Restart: RestartSpec{Policy: RestartOnFailure, Delay: time.Second, MaxDelay: time.Minute, StableAfter: time.Minute},
		Stop:    StopSpec{Signal: syscall.SIGTERM, Timeout: 10 * time.Second, KillTree: true},
		Logs:    LogSpec{MaxSize: 20 << 20, Keep: 5},
	}
	if !reflect.DeepEqual(s, want) {
		t.Fatalf("got %+v\nwant %+v", s, want)
	}
	s, _ = decodeSpec(raw(map[string]any{"type": "oneshot", "command": []any{"x"}}))
	if s.Restart.Policy != RestartNever {
		t.Fatalf("oneshot default policy %s", s.Restart.Policy)
	}
}

func TestDecodeFull(t *testing.T) {
	s, v := decodeSpec(raw(map[string]any{
		"type": "daemon", "command": []any{"python", "api.py"}, "cwd": "/srv/app",
		"runtime": map[string]any{"type": "python-venv", "path": "env"},
		"env":     map[string]any{"A": "1", "B": 2, "C": true}, "env_file": ".env",
		"restart": map[string]any{"policy": "always", "delay": "3s", "max_delay": "1m", "stable_after": "30s"},
		"stop":    map[string]any{"signal": "INT", "timeout": "5s", "kill_tree": false},
		"logs":    map[string]any{"max_size": "1MB", "keep": 2},
	}))
	if err := v.Err(); err != nil {
		t.Fatal(err)
	}
	if s.Env["B"] != "2" || s.Env["C"] != "true" || s.Restart.Delay != 3*time.Second || s.Stop.Signal != syscall.SIGINT ||
		s.Stop.KillTree || s.Logs.MaxSize != 1<<20 || s.Logs.Keep != 2 || s.Runtime["path"] != "env" {
		t.Fatalf("decoded %+v", s)
	}
}

func TestDecodeErrors(t *testing.T) {
	cases := []struct {
		name  string
		cfg   map[string]any
		field string
	}{
		{"no process section", map[string]any{}, "process"},
		{"no command", map[string]any{"process": map[string]any{"cwd": "/tmp"}}, "process.command"},
		{"empty command", map[string]any{"process": map[string]any{"command": []any{}}}, "process.command"},
		{"command not list", map[string]any{"process": map[string]any{"command": "sleep 1"}}, "process.command"},
		{"bad type", map[string]any{"process": map[string]any{"command": []any{"x"}, "type": "forking"}}, "process.type"},
		{"relative cwd", map[string]any{"process": map[string]any{"command": []any{"x"}, "cwd": "rel"}}, "process.cwd"},
		{"bad policy", map[string]any{"process": map[string]any{"command": []any{"x"}, "restart": map[string]any{"policy": "sometimes"}}}, "process.restart.policy"},
		{"bad delay", map[string]any{"process": map[string]any{"command": []any{"x"}, "restart": map[string]any{"delay": "soon"}}}, "process.restart.delay"},
		{"max below delay", map[string]any{"process": map[string]any{"command": []any{"x"}, "restart": map[string]any{"delay": "10s", "max_delay": "1s"}}}, "process.restart.max_delay"},
		{"bad signal", map[string]any{"process": map[string]any{"command": []any{"x"}, "stop": map[string]any{"signal": "STOP"}}}, "process.stop.signal"},
		{"bad size", map[string]any{"process": map[string]any{"command": []any{"x"}, "logs": map[string]any{"max_size": "huge"}}}, "process.logs.max_size"},
		{"unknown key", map[string]any{"process": map[string]any{"command": []any{"x"}, "comand": []any{"x"}}}, "process.comand"},
		{"unknown section", map[string]any{"process": map[string]any{"command": []any{"x"}}, "ref": map[string]any{}}, "ref"},
		{"runtime without type", map[string]any{"process": map[string]any{"command": []any{"x"}, "runtime": map[string]any{"path": "env"}}}, "process.runtime.type"},
	}
	for _, c := range cases {
		_, v := decodeSpec(core.RawSpec{Config: c.cfg})
		if !hasField(v, c.field) {
			t.Errorf("%s: want error on %s, got %v", c.name, c.field, v.Err())
		}
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{"100": 100, "1KB": 1024, "20MB": 20 << 20, "1gb": 1 << 30, "2MiB": 2 << 20, "512 K": 512 << 10} {
		if got, err := ParseSize(in); err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "-1MB", "abc", "1TB"} {
		if _, err := ParseSize(bad); err == nil {
			t.Errorf("ParseSize(%q) succeeded", bad)
		}
	}
}

func TestBackoffDelays(t *testing.T) {
	got := BackoffDelays(RestartSpec{Delay: 3 * time.Second, MaxDelay: 20 * time.Second}, 5)
	want := []time.Duration{3 * time.Second, 6 * time.Second, 12 * time.Second, 20 * time.Second, 20 * time.Second}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestEnvFileAndResolve(t *testing.T) {
	dir := t.TempDir()
	p := dir + "/.env"
	content := "# comment\nexport A=1\nB=\"two words\\n\"\nC='single'\n\nD=plain value\n"
	if err := writeFile(p, content); err != nil {
		t.Fatal(err)
	}
	env, err := parseEnvFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if env["A"] != "1" || env["B"] != "two words\n" || env["C"] != "single" || env["D"] != "plain value" {
		t.Fatalf("env %q", env)
	}
	if err := writeFile(p, "NOEQUALS\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := parseEnvFile(p); err == nil || !strings.Contains(err.Error(), ":1:") {
		t.Fatalf("bad line: %v", err)
	}
	if got, err := resolveExecutable("sh", dir, "/nonexistent:/bin"); err != nil || got != "/bin/sh" {
		t.Fatalf("resolve sh: %q %v", got, err)
	}
	if _, err := resolveExecutable("definitely-not-here", dir, "/bin"); err == nil {
		t.Fatal("resolved a missing executable")
	}
	if _, err := resolveExecutable(".env", dir, ""); err == nil {
		t.Fatal("resolved a non-executable file")
	}
}

// TestBaseEnvDropsManagerVariables: supervised processes get neither the
// manager's ELYSIAN_* variables nor the pre-rename OPS_* ones (SPEC-0011).
func TestBaseEnvDropsManagerVariables(t *testing.T) {
	t.Setenv("ELYSIAN_HOME", "/h")
	t.Setenv("OPS_TOKEN", "t")
	t.Setenv("HEARTH_TOKEN", "t")
	t.Setenv("ELYSIANSTONE", "kept")
	env := baseEnv()
	if _, ok := env["ELYSIAN_HOME"]; ok {
		t.Fatal("ELYSIAN_HOME passed to the child")
	}
	if _, ok := env["HEARTH_TOKEN"]; ok {
		t.Fatal("HEARTH_TOKEN passed to the child")
	}
	if _, ok := env["OPS_TOKEN"]; ok {
		t.Fatal("OPS_TOKEN passed to the child")
	}
	if env["ELYSIANSTONE"] != "kept" {
		t.Fatal("unrelated variable dropped")
	}
}
