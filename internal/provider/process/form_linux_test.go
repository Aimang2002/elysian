package process

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Aimang2002/operations/internal/core"
)

func TestFingerprintCoversProcessSection(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	base := raw(map[string]any{"command": []any{"/bin/sh", "a.sh"}, "env": map[string]any{"A": "1", "B": "2"}})
	same := raw(map[string]any{"command": []any{"/bin/sh", "a.sh"}, "env": map[string]any{"B": "2", "A": "1"}})
	other := raw(map[string]any{"command": []any{"/bin/sh", "b.sh"}, "env": map[string]any{"A": "1", "B": "2"}})
	f1, err := p.Fingerprint(base)
	if err != nil || f1 == "" {
		t.Fatal(err)
	}
	f2, _ := p.Fingerprint(same)
	f3, _ := p.Fingerprint(other)
	if f1 != f2 || f1 == f3 {
		t.Fatalf("fingerprints %s %s %s", f1, f2, f3)
	}
	if _, err := p.Fingerprint(raw(map[string]any{})); err == nil {
		t.Fatal("fingerprint of an invalid spec")
	}
}

func TestRunFingerprintSurvivesReadoption(t *testing.T) {
	e := newEnv(t)
	p1 := e.provider()
	ref := e.ref("fp", nil, nil)
	cleanupGroup(t, p1, ref)
	if err := p1.Start(context.Background(), ref, core.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	o := waitObs(t, p1, ref, "running", func(o core.Observation) bool { return o.Phase == core.PhaseRunning })
	want, _ := p1.Fingerprint(ref.Spec)
	if o.RunFingerprint != want {
		t.Fatalf("run fingerprint %q, want %q", o.RunFingerprint, want)
	}
	// The saved spec changes while the old process keeps running.
	changed := e.ref("fp", map[string]any{"NEW": "1"}, nil)
	o2, _ := p1.Observe(context.Background(), changed)
	if o2.PID != o.PID || o2.RunFingerprint != want {
		t.Fatalf("observing a changed spec touched the instance: %+v", o2)
	}
	p1.Close()
	p2 := e.provider()
	cleanupGroup(t, p2, ref)
	o3, err := p2.Adopt(context.Background(), changed)
	if err != nil || !o3.Adopted || o3.RunFingerprint != want {
		t.Fatalf("after re-adoption: %+v %v", o3, err)
	}
	// A restart picks up the saved spec.
	if err := p2.Stop(context.Background(), changed, core.StopOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := p2.Start(context.Background(), changed, core.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	o4 := waitObs(t, p2, changed, "running", func(o core.Observation) bool { return o.Phase == core.PhaseRunning })
	newFP, _ := p2.Fingerprint(changed.Spec)
	if o4.RunFingerprint != newFP || newFP == want {
		t.Fatalf("after restart: %q (new spec %q)", o4.RunFingerprint, newFP)
	}
	_ = p2.Stop(context.Background(), changed, core.StopOptions{})
}

func codes(issues []core.PreflightIssue) map[string]string {
	out := map[string]string{}
	for _, i := range issues {
		out[i.Code] = i.Field
	}
	return out
}

func TestPreflightWarnings(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "data.txt"), []byte("x"), 0o644)
	_ = os.MkdirAll(filepath.Join(dir, "venv", "bin"), 0o755)
	ctx := context.Background()
	cases := []struct {
		name string
		proc map[string]any
		want map[string]string
	}{
		{"fine", map[string]any{"command": []any{"/bin/sh"}, "cwd": dir}, map[string]string{}},
		{"missing executable", map[string]any{"command": []any{"./nope.sh"}, "cwd": dir}, map[string]string{core.WarnExecutableMissing: "spec.process.command.0"}},
		{"not executable", map[string]any{"command": []any{"data.txt"}, "cwd": dir}, map[string]string{core.WarnExecutableMissing: "spec.process.command.0"}},
		{"not executable path", map[string]any{"command": []any{"./data.txt"}, "cwd": dir}, map[string]string{core.WarnNotExecutable: "spec.process.command.0"}},
		{"bare name missing", map[string]any{"command": []any{"definitely-not-installed-xyz"}, "cwd": dir}, map[string]string{core.WarnExecutableMissing: "spec.process.command.0"}},
		{"cwd missing", map[string]any{"command": []any{"/bin/sh"}, "cwd": dir + "/gone"}, map[string]string{core.WarnCwdMissing: "spec.process.cwd"}},
		{"env file missing", map[string]any{"command": []any{"/bin/sh"}, "cwd": dir, "env_file": ".env"}, map[string]string{core.WarnEnvFileMissing: "spec.process.env_file"}},
		{"venv missing", map[string]any{"command": []any{"python"}, "cwd": dir, "runtime": map[string]any{"type": "python-venv", "path": "env"}},
			map[string]string{core.WarnVenvMissing: "spec.process.runtime.path", core.WarnExecutableMissing: "spec.process.command.0"}},
		{"venv without interpreter", map[string]any{"command": []any{"python"}, "cwd": dir, "runtime": map[string]any{"type": "python-venv", "path": "venv"}},
			map[string]string{core.WarnVenvInterpreterMissing: "spec.process.command.0"}},
		{"login shell names are not checked", map[string]any{"command": []any{"definitely-not-installed-xyz"}, "cwd": dir, "runtime": map[string]any{"type": "shell-login"}}, map[string]string{}},
	}
	for _, c := range cases {
		got := codes(p.Preflight(ctx, raw(c.proc)))
		gb, _ := json.Marshal(got)
		wb, _ := json.Marshal(c.want)
		if string(gb) != string(wb) {
			t.Errorf("%s: got %s, want %s", c.name, gb, wb)
		}
	}
}

func TestTemplatesAreValid(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	tpls := p.Templates()
	if len(tpls) != 3 {
		t.Fatalf("templates %d", len(tpls))
	}
	for _, tpl := range tpls {
		// A template pre-fills no dummy values: on its own it is
		// incomplete, and filling in its placeholders makes it valid.
		raw, _ := json.Marshal(tpl.Unit["spec"].(map[string]any)["process"])
		var proc map[string]any
		_ = json.Unmarshal(raw, &proc)
		if err := p.Validate(core.RawSpec{Config: map[string]any{"process": proc}}); err == nil {
			t.Errorf("template %s: valid without the user's input; it pre-fills dummy values", tpl.ID)
		}
		for path, hint := range tpl.Placeholders {
			if strings.Contains(hint, "/path/to") {
				t.Errorf("template %s: placeholder %s looks like a dummy path", tpl.ID, path)
			}
			fillPlaceholder(proc, strings.Split(strings.TrimPrefix(path, "spec.process."), "."), hint)
		}
		if err := p.Validate(core.RawSpec{Config: map[string]any{"process": proc}}); err != nil {
			t.Errorf("template %s with placeholders filled in: %v", tpl.ID, err)
		}
	}
	if !json.Valid(p.Schema()) {
		t.Fatal("schema is not JSON")
	}
}

func TestUnknownFieldSuggestion(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	err := p.Validate(raw(map[string]any{"comand": []any{"x"}}))
	var ve *core.ValidationError
	if !asValidation(err, &ve) {
		t.Fatalf("%v", err)
	}
	found := false
	for _, f := range ve.Fields {
		if f.Field == "process.comand" && f.Suggestion == "command" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no suggestion: %+v", ve.Fields)
	}
	err = p.Validate(core.RawSpec{Config: map[string]any{"process": map[string]any{"command": []any{"x"}}, "enabeld": true}})
	if !asValidation(err, &ve) || ve.Fields[0].Suggestion != "enabled" {
		t.Fatalf("spec-level suggestion: %v", err)
	}
}

// fillPlaceholder sets path (keys and list indexes) in a decoded JSON tree.
func fillPlaceholder(m map[string]any, path []string, v string) {
	k := path[0]
	if len(path) == 1 {
		m[k] = v
		return
	}
	if i, err := strconv.Atoi(path[1]); err == nil {
		list, _ := m[k].([]any)
		for len(list) <= i {
			list = append(list, "")
		}
		list[i] = v
		m[k] = list
		return
	}
	sub, _ := m[k].(map[string]any)
	if sub == nil {
		sub = map[string]any{}
	}
	m[k] = sub
	fillPlaceholder(sub, path[1:], v)
}
