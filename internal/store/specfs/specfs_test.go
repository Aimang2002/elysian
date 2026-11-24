package specfs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// testValidator mimics the semantic checks of the real validator: known
// provider, command present, dependencies exist and are acyclic.
type testValidator struct{}

func (testValidator) ValidateUnit(u core.Unit, set []core.Unit) error {
	v := &core.ValidationError{}
	if u.Spec.Provider != "process" {
		v.Add("spec.provider", "unknown provider %q", u.Spec.Provider)
	}
	if p, ok := u.Spec.Config["process"].(map[string]any); !ok || p["command"] == nil {
		v.Add("spec.process.command", "required")
	}
	names := map[string]bool{}
	for _, x := range set {
		names[x.Metadata.Name] = true
	}
	for i, d := range u.Spec.DependsOn {
		if !names[core.DependencyName(d)] {
			v.Add("spec.depends_on."+itoa(i)+".unit", "unknown unit %q", d.Unit)
		}
	}
	if c := core.FindCycle(core.DependencyMap(set)); c != nil {
		for _, n := range c {
			if n == u.Metadata.Name {
				return core.Errorf(core.CodeDependencyCycle, "dependency cycle: %s", strings.Join(c, " -> "))
			}
		}
	}
	return v.Err()
}

func itoa(i int) string { return string(rune('0' + i)) }

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func open(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(Options{Dir: dir, Validator: testValidator{}, Debounce: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

const twoUnits = `apiVersion: ops/v1
kind: Unit
metadata: { name: db, title: Database }
spec:
  provider: process
  enabled: true
  process: { command: [sleep, "100"] }
---
apiVersion: ops/v1
kind: Unit
metadata: { name: web }
spec:
  provider: process
  enabled: false
  depends_on: [db]
  health: { type: tcp, port: 8080, interval: 5s }
  process: { command: [sleep, "100"] }
`

func TestLoadMultiDocAndShortDependsOn(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "stack.yaml", twoUnits)
	s := open(t, dir)
	units, _ := s.List(context.Background())
	if len(units) != 2 || units[0].Metadata.Name != "db" || units[1].Metadata.Name != "web" {
		t.Fatalf("units %+v", units)
	}
	web := units[1]
	if len(web.Spec.DependsOn) != 1 || web.Spec.DependsOn[0].Unit != "db" || web.Spec.DependsOn[0].EffectiveCondition() != core.ConditionStarted {
		t.Fatalf("depends_on %+v", web.Spec.DependsOn)
	}
	if web.Spec.Health.Interval.D() != 5*time.Second || web.Spec.Health.Config["port"] != 8080 {
		t.Fatalf("health %+v", web.Spec.Health)
	}
	if len(s.Problems(context.Background())) != 0 {
		t.Fatalf("problems %+v", s.Problems(context.Background()))
	}
}

func TestErrorsAreLocatedToFileAndField(t *testing.T) {
	cases := []struct {
		name, content, field string
		line                 int
	}{
		{"syntax", "apiVersion: ops/v1\nkind: [unclosed\n", "", -1},
		{"unknown top-level", "apiVersion: ops/v1\nkind: Unit\nmetdata: {name: x}\nspec: {provider: process}\n", "metdata", 3},
		{"bad name", "apiVersion: ops/v1\nkind: Unit\nmetadata:\n  name: Bad_Name\nspec: {provider: process, process: {command: [x]}}\n", "metadata.name", 4},
		{"semantic", "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: x}\nspec:\n  provider: process\n  process:\n    cwd: /tmp\n", "spec.process.command", 6},
		{"bad duration", "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: x}\nspec:\n  provider: process\n  process: {command: [x]}\n  health:\n    type: tcp\n    interval: soon\n", "spec.health.interval", 9},
		{"unknown dependency", "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: x}\nspec:\n  provider: process\n  process: {command: [x]}\n  depends_on:\n    - nothere\n", "spec.depends_on.0.unit", 8},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, "x.yaml", c.content)
			s := open(t, dir)
			probs := s.Problems(context.Background())
			if len(probs) != 1 || len(probs[0].Errors) == 0 {
				t.Fatalf("problems %+v", probs)
			}
			fe := probs[0].Errors[0]
			lineOK := fe.Line == c.line || (c.line == -1 && fe.Line > 0)
			if fe.File != "x.yaml" || fe.Field != c.field || !lineOK {
				t.Fatalf("got %+v, want field %q line %d", fe, c.field, c.line)
			}
			if units, _ := s.List(context.Background()); len(units) != 0 {
				t.Fatalf("invalid file produced units %+v", units)
			}
		})
	}
}

func TestDuplicateNamesAcrossFiles(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.yaml", "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: x}\nspec: {provider: process, process: {command: [a]}}\n")
	write(t, dir, "b.yaml", "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: x}\nspec: {provider: process, process: {command: [b]}}\n")
	s := open(t, dir)
	u, err := s.Get(context.Background(), "x")
	if err != nil || u.Spec.Config["process"].(map[string]any)["command"].([]any)[0] != "a" {
		t.Fatalf("got %+v %v", u, err)
	}
	probs := s.Problems(context.Background())
	if len(probs) != 1 || probs[0].File != "b.yaml" || !strings.Contains(probs[0].Errors[0].Message, "a.yaml") {
		t.Fatalf("problems %+v", probs)
	}
}

func newUnit(name string, deps ...string) core.Unit {
	u := core.Unit{Metadata: core.Metadata{Name: name}, Spec: core.Spec{Provider: "process", Enabled: true,
		Config: map[string]any{"process": map[string]any{"command": []any{"sleep", "1"}}}}}
	for _, d := range deps {
		u.Spec.DependsOn = append(u.Spec.DependsOn, core.Dependency{Unit: d})
	}
	return u
}

func TestPutGetDeleteAtomic(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s := open(t, dir)
	if err := s.Put(ctx, newUnit("db")); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, newUnit("web", "db")); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, "web")
	if err != nil || got.APIVersion != core.APIVersion || got.Spec.DependsOn[0].Unit != "db" {
		t.Fatalf("get %+v %v", got, err)
	}
	// The file on disk round-trips through a fresh store.
	s2 := open(t, dir)
	if units, _ := s2.List(ctx); len(units) != 2 {
		t.Fatalf("reloaded %d units", len(units))
	}
	// No temp files are left behind.
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Errorf("leftover temp file %s", e.Name())
		}
	}
	// Invalid updates are rejected and do not touch the file.
	before, _ := os.ReadFile(filepath.Join(dir, "web.yaml"))
	bad := newUnit("web", "db")
	bad.Spec.Config = map[string]any{"process": map[string]any{}}
	if err := s.Put(ctx, bad); !core.IsCode(err, core.CodeValidationFailed) {
		t.Fatalf("invalid put: %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "web.yaml"))
	if string(before) != string(after) {
		t.Fatal("rejected put modified the file")
	}
	// Deleting a dependency is refused.
	if err := s.Delete(ctx, "db"); !core.IsCode(err, core.CodeConflict) {
		t.Fatalf("delete dependency: %v", err)
	}
	if err := s.Delete(ctx, "web"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "web.yaml")); !os.IsNotExist(err) {
		t.Fatalf("file still there: %v", err)
	}
	if _, err := s.Get(ctx, "web"); !core.IsCode(err, core.CodeNotFound) {
		t.Fatalf("deleted unit still present: %v", err)
	}
}

func TestPutRejectsDependencyCycle(t *testing.T) {
	ctx := context.Background()
	s := open(t, t.TempDir())
	_ = s.Put(ctx, newUnit("a"))
	_ = s.Put(ctx, newUnit("b", "a"))
	if err := s.Put(ctx, newUnit("a", "b")); !core.IsCode(err, core.CodeDependencyCycle) {
		t.Fatalf("cyclic put: %v", err)
	}
	u, _ := s.Get(ctx, "a")
	if len(u.Spec.DependsOn) != 0 {
		t.Fatal("cyclic spec was stored")
	}
}

func TestMultiDocFileUpdateKeepsOtherDocs(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	write(t, dir, "stack.yaml", twoUnits)
	s := open(t, dir)
	db, _ := s.Get(ctx, "db")
	db.Metadata.Title = "Changed"
	if err := s.Put(ctx, db); err != nil {
		t.Fatal(err)
	}
	s2 := open(t, dir)
	units, _ := s2.List(ctx)
	if len(units) != 2 || units[0].Metadata.Title != "Changed" {
		t.Fatalf("units %+v", units)
	}
}

// next returns the next change other than SpecProblemsChanged.
func next(t *testing.T, ch <-chan core.SpecChange) core.SpecChange {
	t.Helper()
	for {
		select {
		case c := <-ch:
			if c.Kind == core.SpecProblemsChanged {
				continue
			}
			return c
		case <-time.After(5 * time.Second):
			t.Fatal("no spec change delivered")
			return core.SpecChange{}
		}
	}
}

func nextProblems(t *testing.T, ch <-chan core.SpecChange) []core.SpecProblem {
	t.Helper()
	for {
		select {
		case c := <-ch:
			if c.Kind == core.SpecProblemsChanged {
				return c.Problems
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no problems change delivered")
			return nil
		}
	}
}

func TestProblemsChangedInBothDirections(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	s := open(t, dir)
	ch, _ := s.Watch(ctx)
	go func() { _ = s.Run(ctx) }()
	good := "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: x}\nspec: {provider: process, process: {command: [a]}}\n"
	write(t, dir, "x.yaml", "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: x\n")
	if p := nextProblems(t, ch); len(p) != 1 || p[0].File != "x.yaml" {
		t.Fatalf("after breaking: %+v", p)
	}
	write(t, dir, "x.yaml", good)
	if p := nextProblems(t, ch); p == nil || len(p) != 0 {
		t.Fatalf("after fixing: %+v", p)
	}
	write(t, dir, "y.yaml", "not: [valid\n")
	if p := nextProblems(t, ch); len(p) != 1 || p[0].File != "y.yaml" {
		t.Fatalf("second problem: %+v", p)
	}
	if err := os.Remove(filepath.Join(dir, "y.yaml")); err != nil {
		t.Fatal(err)
	}
	if p := nextProblems(t, ch); p == nil || len(p) != 0 {
		t.Fatalf("after removing the invalid file: %+v", p)
	}
	if len(s.Problems(ctx)) != 0 {
		t.Fatal("store still reports problems")
	}
}

func TestWatchExternalEdits(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	write(t, dir, "x.yaml", "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: x, title: One}\nspec: {provider: process, process: {command: [a]}}\n")
	s := open(t, dir)
	ch, _ := s.Watch(ctx)
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()

	write(t, dir, "y.yaml", "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: y}\nspec: {provider: process, process: {command: [a]}}\n")
	if c := next(t, ch); c.Kind != core.SpecAdded || c.Unit.Metadata.Name != "y" {
		t.Fatalf("got %+v", c)
	}
	write(t, dir, "x.yaml", "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: x, title: Two}\nspec: {provider: process, process: {command: [a]}}\n")
	if c := next(t, ch); c.Kind != core.SpecUpdated || c.Unit.Metadata.Title != "Two" {
		t.Fatalf("got %+v", c)
	}
	// Breaking the file keeps the last valid unit and reports the problem.
	write(t, dir, "x.yaml", "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: x\n")
	c := next(t, ch)
	if c.Kind != core.SpecInvalid || c.Problem.File != "x.yaml" {
		t.Fatalf("got %+v", c)
	}
	if u, err := s.Get(ctx, "x"); err != nil || u.Metadata.Title != "Two" {
		t.Fatalf("last valid unit lost: %+v %v", u, err)
	}
	if err := os.Remove(filepath.Join(dir, "y.yaml")); err != nil {
		t.Fatal(err)
	}
	if c := next(t, ch); c.Kind != core.SpecRemoved || c.Unit.Metadata.Name != "y" {
		t.Fatalf("got %+v", c)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
