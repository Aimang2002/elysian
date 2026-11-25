// Package groupfs stores group definitions as one YAML file per group in
// groups.d/<name>.yaml. Files are read on every list, so hand edits take
// effect at the next read; writes are atomic.
package groupfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/fsutil"
)

// Store is a core.GroupStore on a directory.
type Store struct {
	dir string
	mu  sync.Mutex
}

var _ core.GroupStore = (*Store)(nil)

// Open creates the directory (0700) when missing.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("groups directory: %w", err)
	}
	return &Store{dir: dir}, nil
}

// Dir returns the directory.
func (s *Store) Dir() string { return s.dir }

// ListGroups implements core.GroupStore.
func (s *Store) ListGroups(context.Context) ([]core.Group, []core.SpecProblem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, nil, err
	}
	groups := []core.Group{}
	var problems []core.SpecProblem
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") || (!strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml")) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.dir, name))
		if err != nil {
			problems = append(problems, problem(name, "", err.Error()))
			continue
		}
		g, errs := decode(name, data)
		if len(errs) > 0 {
			problems = append(problems, core.SpecProblem{File: name, Errors: errs})
			continue
		}
		groups = append(groups, g)
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].Metadata.Name < groups[j].Metadata.Name })
	return groups, problems, nil
}

func problem(file, field, msg string) core.SpecProblem {
	return core.SpecProblem{File: file, Errors: []core.FieldError{{File: file, Field: field, Code: core.FieldInvalid, Message: msg}}}
}

func decode(file string, data []byte) (core.Group, []core.FieldError) {
	var g core.Group
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&g); err != nil {
		return g, []core.FieldError{{File: file, Code: core.FieldInvalid, Message: err.Error()}}
	}
	var out []core.FieldError
	if g.Kind != core.KindGroup {
		out = append(out, core.FieldError{File: file, Field: "kind", Code: core.FieldConst, Params: core.P("value", core.KindGroup), Message: "must be \"Group\""})
	}
	if err := core.ValidateGroup(g); err != nil {
		var ve *core.ValidationError
		if errors.As(err, &ve) {
			for _, f := range ve.Fields {
				f.File = file
				out = append(out, f)
			}
		}
	}
	base := strings.TrimSuffix(strings.TrimSuffix(file, ".yaml"), ".yml")
	if g.Metadata.Name != "" && g.Metadata.Name != base {
		out = append(out, core.FieldError{File: file, Field: "metadata.name", Code: core.FieldInvalid, Params: core.P("value", g.Metadata.Name),
			Message: fmt.Sprintf("must match the file name (%s)", base)})
	}
	return g, out
}

// PutGroup implements core.GroupStore.
func (s *Store) PutGroup(_ context.Context, g core.Group) (core.Group, error) {
	if g.APIVersion == "" {
		g.APIVersion = core.APIVersion
	}
	if g.Kind == "" {
		g.Kind = core.KindGroup
	}
	if err := core.ValidateGroup(g); err != nil {
		return core.Group{}, err
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(g); err != nil {
		return core.Group{}, err
	}
	_ = enc.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	// A definition written as name.yml by hand is replaced, not duplicated.
	alt := filepath.Join(s.dir, g.Metadata.Name+".yml")
	if err := fsutil.AtomicWrite(filepath.Join(s.dir, g.Metadata.Name+".yaml"), buf.Bytes(), 0o640); err != nil {
		return core.Group{}, err
	}
	if _, err := os.Stat(alt); err == nil {
		if err := os.Remove(alt); err != nil {
			return core.Group{}, err
		}
	}
	return g, fsutil.SyncDir(s.dir)
}

// DeleteGroup implements core.GroupStore.
func (s *Store) DeleteGroup(_ context.Context, name string) error {
	if err := core.ValidateUnitName(name); err != nil {
		return core.Errorf(core.CodeNotFound, "group %q not found", name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := false
	for _, ext := range []string{".yaml", ".yml"} {
		err := os.Remove(filepath.Join(s.dir, name+ext))
		switch {
		case err == nil:
			removed = true
		case !errors.Is(err, os.ErrNotExist):
			return err
		}
	}
	if !removed {
		return core.Errorf(core.CodeNotFound, "group %q has no definition", name).WithHint("units may still reference the name; it is then shown as an undefined group")
	}
	return fsutil.SyncDir(s.dir)
}
