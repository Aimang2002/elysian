// Package runtime defines the Runtime extension point of the process
// provider: presets (python-venv, shell-login, ...) that only expand into a
// plain command and environment. The core never knows about them.
package runtime

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Aimang2002/operations/internal/core"
)

// Context is the command being prepared. Runtimes modify it in place.
type Context struct {
	// Dir is the absolute working directory.
	Dir string
	// Command is argv; Command[0] may still be a bare name, resolved
	// against PATH from Env after all runtimes have been applied.
	Command []string
	// Env is the environment as a map.
	Env map[string]string
}

// Runtime is one environment preset.
//
// Contract for implementers: Validate checks only the preset's own keys
// (the "type" key is reserved) and returns a *core.ValidationError with
// paths relative to the runtime mapping; Apply must only rewrite Command
// and Env (no side effects) and fail with a clear message when the
// environment it expects (for example the venv directory) is missing.
type Runtime interface {
	Name() string
	Validate(cfg map[string]any) error
	Apply(cfg map[string]any, c *Context) error
}

// Registry is the Runtime registry.
type Registry = core.Registry[Runtime]

// NewRegistry creates a registry with the built-in presets.
func NewRegistry() *Registry {
	r := core.NewRegistry[Runtime]("runtime")
	_ = r.Register(PythonVenv{}.Name(), PythonVenv{})
	_ = r.Register(ShellLogin{}.Name(), ShellLogin{})
	return r
}

func checkKeys(cfg map[string]any, allowed ...string) *core.ValidationError {
	v := &core.ValidationError{}
	ok := map[string]bool{"type": true}
	for _, a := range allowed {
		ok[a] = true
	}
	known := append([]string{"type"}, allowed...)
	keys := make([]string, 0, len(cfg))
	for k := range cfg {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !ok[k] {
			v.AddUnknown(k, k, known)
		}
	}
	return v
}

func str(cfg map[string]any, key string) (string, bool) {
	v, ok := cfg[key]
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

// PythonVenv activates a Python virtual environment: VIRTUAL_ENV is set,
// <venv>/bin is put first on PATH and PYTHONHOME is removed. Keys: path
// (required; relative to the working directory or absolute).
type PythonVenv struct{}

// Name implements Runtime.
func (PythonVenv) Name() string { return "python-venv" }

// Validate implements Runtime.
func (PythonVenv) Validate(cfg map[string]any) error {
	v := checkKeys(cfg, "path")
	if p, ok := str(cfg, "path"); !ok || p == "" {
		v.AddC("path", core.FieldRequired, nil, "required: the virtual environment directory")
	}
	return v.Err()
}

// Apply implements Runtime.
func (PythonVenv) Apply(cfg map[string]any, c *Context) error {
	p, _ := str(cfg, "path")
	if !filepath.IsAbs(p) {
		p = filepath.Join(c.Dir, p)
	}
	bin := filepath.Join(p, "bin")
	if fi, err := os.Stat(bin); err != nil || !fi.IsDir() {
		return fmt.Errorf("python-venv: %s is not a virtual environment (no bin/ directory)", p)
	}
	c.Env["VIRTUAL_ENV"] = p
	c.Env["PATH"] = prependPath(bin, c.Env["PATH"])
	delete(c.Env, "PYTHONHOME")
	return nil
}

// ShellLogin runs the command through a login shell so that the user's
// profile (nvm, conda, PATH additions) is loaded:
// <shell> -l -c 'exec "$@"' ops-shell <command...>. Keys: shell (absolute
// path, default /bin/bash).
type ShellLogin struct{}

// Name implements Runtime.
func (ShellLogin) Name() string { return "shell-login" }

// Validate implements Runtime.
func (ShellLogin) Validate(cfg map[string]any) error {
	v := checkKeys(cfg, "shell")
	if s, ok := cfg["shell"]; ok {
		if p, isStr := s.(string); !isStr || !filepath.IsAbs(p) {
			v.AddC("shell", core.FieldAbsolutePath, nil, "must be an absolute path")
		}
	}
	return v.Err()
}

// Apply implements Runtime.
func (ShellLogin) Apply(cfg map[string]any, c *Context) error {
	shell, ok := str(cfg, "shell")
	if !ok || shell == "" {
		shell = "/bin/bash"
	}
	c.Command = append([]string{shell, "-l", "-c", `exec "$@"`, "ops-shell"}, c.Command...)
	return nil
}

func prependPath(dir, path string) string {
	if path == "" {
		return dir
	}
	parts := strings.Split(path, ":")
	out := []string{dir}
	for _, p := range parts {
		if p != dir && p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, ":")
}
