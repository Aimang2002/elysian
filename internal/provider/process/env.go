package process

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/Aimang2002/elysian/internal/core"
)

// baseEnv returns the manager's environment minus its own variables:
// ELYSIAN_* and the pre-rename HEARTH_* (SPEC-0016) and OPS_* (SPEC-0011).
func baseEnv() map[string]string {
	env := map[string]string{}
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || isManagerEnv(k) {
			continue
		}
		env[k] = v
	}
	return env
}

// isManagerEnv reports whether k is one of the manager's own variables.
func isManagerEnv(k string) bool {
	return strings.HasPrefix(k, "ELYSIAN_") || strings.HasPrefix(k, "HEARTH_") || strings.HasPrefix(k, "OPS_")
}

// parseEnvFile reads KEY=VALUE lines. Blank lines and lines starting with
// '#' are ignored; an optional "export " prefix is accepted; values may be
// wrapped in single or double quotes (double quotes support \n, \t, \" and
// \\ escapes).
func parseEnvFile(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read env_file: %w", err)
	}
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" || strings.ContainsAny(k, " \t") {
			return nil, fmt.Errorf("env_file %s:%d: expected KEY=VALUE", path, n)
		}
		v = strings.TrimSpace(v)
		switch {
		case len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"':
			uq, err := strconv.Unquote(v)
			if err != nil {
				return nil, fmt.Errorf("env_file %s:%d: bad quoting", path, n)
			}
			v = uq
		case len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'':
			v = v[1 : len(v)-1]
		}
		out[k] = v
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read env_file: %w", err)
	}
	return out, nil
}

// envList turns an environment map into a sorted KEY=VALUE list.
func envList(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// resolveExecutable turns argv[0] into an absolute path: names with a
// slash are relative to dir, bare names are searched in path.
func resolveExecutable(name, dir, path string) (string, error) {
	if strings.Contains(name, "/") {
		if !filepath.IsAbs(name) {
			name = filepath.Join(dir, name)
		}
		if err := executable(name); err != nil {
			return "", err
		}
		return name, nil
	}
	for _, d := range filepath.SplitList(path) {
		if d == "" {
			d = "."
		}
		if !filepath.IsAbs(d) {
			d = filepath.Join(dir, d)
		}
		candidate := filepath.Join(d, name)
		if executable(candidate) == nil {
			return candidate, nil
		}
	}
	return "", &startError{cause: core.StartCauseExecutableMissing, path: name, err: fmt.Errorf("executable %q not found in PATH %q", name, path)}
}

func executable(p string) error {
	fi, err := os.Stat(p)
	if err != nil {
		cause := core.StartCauseExecutableMissing
		if errors.Is(err, fs.ErrPermission) {
			cause = core.StartCausePermissionDenied
		}
		return &startError{cause: cause, path: p, err: fmt.Errorf("executable %s: %w", p, err)}
	}
	if fi.IsDir() || fi.Mode().Perm()&0o111 == 0 {
		return &startError{cause: core.StartCauseNotExecutable, path: p, err: fmt.Errorf("%s is not an executable file", p)}
	}
	return nil
}
