package runtime

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Aimang2002/operations/internal/core"
)

func TestRegistry(t *testing.T) {
	r := NewRegistry()
	if got := strings.Join(r.Names(), ","); got != "python-venv,shell-login" {
		t.Fatal(got)
	}
}

func TestPythonVenv(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "env", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	rt := PythonVenv{}
	cfg := map[string]any{"type": "python-venv", "path": "env"}
	if err := rt.Validate(cfg); err != nil {
		t.Fatal(err)
	}
	c := &Context{Dir: dir, Command: []string{"python", "api.py"}, Env: map[string]string{"PATH": "/usr/bin:/bin", "PYTHONHOME": "/x"}}
	if err := rt.Apply(cfg, c); err != nil {
		t.Fatal(err)
	}
	venv := filepath.Join(dir, "env")
	if c.Env["VIRTUAL_ENV"] != venv || c.Env["PATH"] != venv+"/bin:/usr/bin:/bin" || c.Env["PYTHONHOME"] != "" {
		t.Fatalf("env %v", c.Env)
	}
	if err := rt.Apply(map[string]any{"path": "missing"}, c); err == nil {
		t.Fatal("missing venv accepted")
	}
	err := rt.Validate(map[string]any{"type": "python-venv", "pth": "env"})
	if err == nil || !strings.Contains(err.Error(), "pth: unknown field") || !strings.Contains(err.Error(), "path: required") {
		t.Fatalf("validate: %v", err)
	}
	if core.CodeOf(err) != core.CodeValidationFailed {
		t.Fatal(core.CodeOf(err))
	}
}

func TestShellLogin(t *testing.T) {
	rt := ShellLogin{}
	c := &Context{Command: []string{"node", "server.js"}, Env: map[string]string{}}
	if err := rt.Apply(map[string]any{"type": "shell-login"}, c); err != nil {
		t.Fatal(err)
	}
	want := []string{"/bin/bash", "-l", "-c", `exec "$@"`, "ops-shell", "node", "server.js"}
	if !reflect.DeepEqual(c.Command, want) {
		t.Fatalf("command %q", c.Command)
	}
	if err := rt.Validate(map[string]any{"shell": "bash"}); err == nil {
		t.Fatal("relative shell accepted")
	}
	if err := rt.Validate(map[string]any{"shell": "/bin/zsh"}); err != nil {
		t.Fatal(err)
	}
}
