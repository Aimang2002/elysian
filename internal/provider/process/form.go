package process

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/Aimang2002/operations/internal/core"
)

// fingerprintOf digests everything in the process section: for this
// provider every process field (command, cwd, env, env_file, runtime,
// runner, restart, stop, logs) takes effect at the next start, while the
// generic unit fields apply immediately.
func fingerprintOf(s Spec) string {
	b, err := json.Marshal(s)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:12])
}

// Fingerprint implements core.ConfigFingerprinter.
func (p *Provider) Fingerprint(raw core.RawSpec) (string, error) {
	s, v := decodeSpec(raw)
	if err := v.Err(); err != nil {
		return "", err
	}
	return fingerprintOf(s), nil
}

// Templates implements core.Templater.
func (p *Provider) Templates() []core.Template {
	unit := func(process map[string]any) map[string]any {
		return map[string]any{
			"apiVersion": core.APIVersion, "kind": core.KindUnit,
			"metadata": map[string]any{"name": ""},
			"spec":     map[string]any{"provider": Kind, "enabled": false, "process": process},
		}
	}
	return []core.Template{
		{
			ID: "executable", Title: "可执行文件或脚本",
			Description: "直接运行一个二进制程序或带解释器声明的脚本；工作目录通常是它所在的目录。",
			Unit:        unit(map[string]any{"command": []any{}}),
			Placeholders: map[string]string{
				"spec.process.command.0": "/home/me/app/server",
				"spec.process.command.1": "--port=8080",
				"spec.process.cwd":       "/home/me/app",
			},
		},
		{
			ID: "python-venv", Title: "Python 程序（虚拟环境）",
			Description: "在项目的虚拟环境里运行 Python 脚本；python 从虚拟环境的 bin 目录解析。",
			// "python" is meaningful: the runtime resolves it inside the venv.
			Unit: unit(map[string]any{
				"command": []any{"python"},
				"runtime": map[string]any{"type": "python-venv"},
			}),
			Placeholders: map[string]string{
				"spec.process.command.1":    "main.py",
				"spec.process.cwd":          "/home/me/project",
				"spec.process.runtime.path": "venv",
			},
		},
		{
			ID: "shell-login", Title: "Shell 命令行",
			Description: "经登录 shell 运行，能用到 ~/.profile 里的环境（例如 nvm 提供的 node、npm）。",
			Unit: unit(map[string]any{
				"command": []any{},
				"runtime": map[string]any{"type": "shell-login"},
			}),
			Placeholders: map[string]string{
				"spec.process.command.0": "npm",
				"spec.process.command.1": "start",
				"spec.process.cwd":       "/home/me/project",
			},
		},
	}
}

// Preflight implements core.Preflighter. It only reads the file system.
// Its answers reveal whether paths exist, so the job engine runs it only
// for principals the policy allows to save the unit.
func (p *Provider) Preflight(_ context.Context, raw core.RawSpec) []core.PreflightIssue {
	s, v := decodeSpec(raw)
	if v.Err() != nil {
		return nil
	}
	var out []core.PreflightIssue
	warn := func(code, field, msg string, params map[string]string) {
		out = append(out, core.PreflightIssue{Code: code, Field: field, Message: msg, Params: params})
	}
	dir := s.Cwd
	if dir == "" {
		dir = p.opts.HomeDir
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		warn(core.WarnCwdMissing, "spec.process.cwd", "working directory does not exist", map[string]string{"path": dir})
	}
	if s.EnvFile != "" {
		path := s.EnvFile
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		if _, err := os.Stat(path); err != nil {
			warn(core.WarnEnvFileMissing, "spec.process.env_file", "env_file does not exist", map[string]string{"path": path})
		}
	}
	runtimeType, _ := s.Runtime["type"].(string)
	pathEnv := s.Env["PATH"]
	if pathEnv == "" {
		pathEnv = os.Getenv("PATH")
	}
	venvBin := ""
	if runtimeType == "python-venv" {
		venv, _ := s.Runtime["path"].(string)
		if !filepath.IsAbs(venv) {
			venv = filepath.Join(dir, venv)
		}
		venvBin = filepath.Join(venv, "bin")
		if fi, err := os.Stat(venvBin); err != nil || !fi.IsDir() {
			warn(core.WarnVenvMissing, "spec.process.runtime.path", "virtual environment not found", map[string]string{"path": venv})
			venvBin = ""
		}
	}
	if len(s.Command) == 0 {
		return out
	}
	name := s.Command[0]
	switch {
	case strings.Contains(name, "/"):
		path := name
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		fi, err := os.Stat(path)
		switch {
		case err != nil:
			warn(core.WarnExecutableMissing, "spec.process.command.0", "executable does not exist", map[string]string{"path": path})
		case fi.IsDir() || fi.Mode().Perm()&0o111 == 0:
			warn(core.WarnNotExecutable, "spec.process.command.0", "file is not executable", map[string]string{"path": path})
		}
	case runtimeType == "shell-login":
		// Resolved by the login shell's PATH, which only the shell knows.
	case runtimeType == "python-venv" && venvBin != "":
		if executable(filepath.Join(venvBin, name)) != nil {
			warn(core.WarnVenvInterpreterMissing, "spec.process.command.0", "interpreter not found in the virtual environment", map[string]string{"name": name, "path": venvBin})
		}
	default:
		if _, err := resolveExecutable(name, dir, pathEnv); err != nil {
			warn(core.WarnExecutableMissing, "spec.process.command.0", "executable not found in PATH", map[string]string{"name": name})
		}
	}
	return out
}
