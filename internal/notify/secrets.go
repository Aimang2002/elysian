package notify

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"gopkg.in/yaml.v3"

	"github.com/Aimang2002/elysian/internal/core"
)

// SecretsFileName is the secrets file inside ELYSIAN_HOME.
const SecretsFileName = "secrets.yaml"

// ErrSecretsMode is returned when the secrets file can be read by other
// users: it is not used until its mode is 0600 (or stricter).
var ErrSecretsMode = errors.New("secrets file must not be readable by group or others (chmod 600)")

// FileSecrets reads secrets from a YAML file of name: value pairs on every
// lookup, so edits apply without a restart. Values never appear in errors.
type FileSecrets struct {
	Path string
}

var _ core.SecretSource = FileSecrets{}

// load reads the whole file; a missing file is an empty set.
func (f FileSecrets) load() (map[string]string, error) {
	fi, err := os.Stat(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("secrets file: %w", err)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return nil, ErrSecretsMode
	}
	data, err := os.ReadFile(f.Path)
	if err != nil {
		return nil, fmt.Errorf("secrets file: %w", err)
	}
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		// The YAML error may quote the file's text; do not pass it on.
		return nil, errors.New("secrets file is not a valid YAML mapping of names to values")
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		switch t := v.(type) {
		case string:
			out[k] = t
		case nil:
		default:
			out[k] = fmt.Sprint(t)
		}
	}
	return out, nil
}

// Secret implements core.SecretSource.
func (f FileSecrets) Secret(name string) (string, bool, error) {
	m, err := f.load()
	if err != nil {
		return "", false, err
	}
	v, ok := m[name]
	return v, ok && v != "", nil
}

// Values returns every secret value of the file (for the redactor: the
// values are matched verbatim and never stored elsewhere). A missing file
// has none.
func (f FileSecrets) Values() ([]string, error) {
	m, err := f.load()
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out, nil
}

// Configured reports which of names have a non-empty value; err explains a
// file that cannot be used (permissions, syntax).
func (f FileSecrets) Configured(names ...string) (map[string]bool, error) {
	out := map[string]bool{}
	m, err := f.load()
	for _, n := range names {
		out[n] = err == nil && m[n] != ""
	}
	return out, err
}
