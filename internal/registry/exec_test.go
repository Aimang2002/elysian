package registry

import (
	"encoding/json"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/probe"
	"github.com/Aimang2002/elysian/internal/provider/docker"
	"github.com/Aimang2002/elysian/internal/provider/process"
	"github.com/Aimang2002/elysian/internal/provider/systemd"
)

// notExec are the fields of the unit structure that were reviewed and are
// not execution fields (SPEC-0012 3.1), with the reason. A new field fails
// TestExecFieldsReviewed until it is added here or to ExecFields.
var notExec = map[string]string{
	"apiVersion":                        "document format",
	"kind":                              "document format",
	"metadata.name":                     "naming",
	"metadata.title":                    "naming",
	"metadata.group":                    "classification",
	"metadata.tags":                     "classification",
	"spec.provider":                     "immutable after creation; the provider sections decide what runs",
	"spec.enabled":                      "start on boot of what is already defined",
	"spec.protected":                    "a guard, runs nothing",
	"spec.access_path":                  "admin-only flag (ADR-0013), runs nothing",
	"spec.access_check":                 "an HTTP probe the panel sends, runs nothing",
	"spec.auto_repair":                  "starts what is already defined",
	"spec.depends_on":                   "orders what is already defined",
	"spec.notify":                       "notification routing",
	"spec.links":                        "shown on the page",
	"spec.health.type":                  "a cmd probe needs spec.health.command, which is an execution field",
	"spec.health.interval":              "timing",
	"spec.health.timeout":               "timing",
	"spec.health.failures":              "threshold",
	"spec.health.start_period":          "timing",
	"spec.health.on_unhealthy":          "restarts what is already defined",
	"spec.health.host":                  "tcp probe: connects only",
	"spec.health.port":                  "tcp probe: connects only",
	"spec.health.url":                   "http probe: requests only",
	"spec.health.expect_status":         "http probe",
	"spec.health.body_contains":         "http probe",
	"spec.process.type":                 "daemon or oneshot: how the defined command is supervised",
	"spec.process.restart.policy":       "supervision of the defined command",
	"spec.process.restart.delay":        "supervision of the defined command",
	"spec.process.restart.max_delay":    "supervision of the defined command",
	"spec.process.restart.stable_after": "supervision of the defined command",
	"spec.process.stop.signal":          "how the defined command is stopped",
	"spec.process.stop.timeout":         "how the defined command is stopped",
	"spec.process.stop.kill_tree":       "how the defined command is stopped",
	"spec.process.logs.max_size":        "log rotation",
	"spec.process.logs.keep":            "log rotation",
	"spec.docker.container":             "names an existing container a person created; immutable",
	"spec.systemd.scope":                "names an existing unit a person created; immutable",
	"spec.systemd.unit":                 "names an existing unit a person created; immutable",
}

// jsonFields lists the JSON field names of a struct type (inline Config
// maps have no name).
func jsonFields(t reflect.Type) []string {
	var out []string
	for i := range t.NumField() {
		tag := strings.Split(t.Field(i).Tag.Get("json"), ",")[0]
		if tag != "" && tag != "-" {
			out = append(out, tag)
		}
	}
	return out
}

// schemaLeaves lists the leaf property paths of a JSON schema below prefix.
func schemaLeaves(t *testing.T, prefix string, s map[string]any) []string {
	t.Helper()
	props, _ := s["properties"].(map[string]any)
	if len(props) == 0 {
		return []string{prefix}
	}
	var out []string
	for k, v := range props {
		m, _ := v.(map[string]any)
		out = append(out, schemaLeaves(t, prefix+"."+k, m)...)
	}
	return out
}

func providerLeaves(t *testing.T, sch core.JSONSchema) []string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(sch, &m); err != nil {
		t.Fatal(err)
	}
	return schemaLeaves(t, "spec", m)
}

// TestExecFieldsReviewed walks every field of the unit structure (generic
// fields, the providers' schemas, the probes' fields) and requires each to
// be an execution field (or below one) or reviewed in notExec.
func TestExecFieldsReviewed(t *testing.T) {
	var all []string
	for _, f := range jsonFields(reflect.TypeOf(core.Unit{})) {
		if f != "metadata" && f != "spec" {
			all = append(all, f)
		}
	}
	for _, f := range jsonFields(reflect.TypeOf(core.Metadata{})) {
		all = append(all, "metadata."+f)
	}
	for _, f := range jsonFields(reflect.TypeOf(core.Spec{})) {
		if f != "health" {
			all = append(all, "spec."+f)
		}
	}
	for _, f := range jsonFields(reflect.TypeOf(core.HealthSpec{})) {
		all = append(all, "spec.health."+f)
	}
	pr := probe.NewRegistry(nil)
	for _, name := range pr.Names() {
		f, _ := pr.Get(name)
		pf, ok := f.(core.ProbeFields)
		if !ok {
			t.Fatalf("probe %s has no Fields: review it by hand and extend this test", name)
		}
		for k := range pf.Fields() {
			all = append(all, "spec.health."+k)
		}
	}
	for _, sch := range []core.JSONSchema{(&process.Provider{}).Schema(), (&docker.Provider{}).Schema(), (&systemd.Provider{}).Schema()} {
		all = append(all, providerLeaves(t, sch)...)
	}
	sort.Strings(all)
	all = slices.Compact(all)
	isExec := func(p string) bool {
		for _, f := range ExecFields {
			if p == f.Path || strings.HasPrefix(p, f.Path+".") {
				return true
			}
		}
		return false
	}
	for _, p := range all {
		if !isExec(p) && notExec[p] == "" {
			t.Errorf("%s is neither in ExecFields nor reviewed in notExec: decide whether it changes what the panel executes", p)
		}
		if isExec(p) && notExec[p] != "" {
			t.Errorf("%s is both an execution field and in notExec", p)
		}
	}
	for p := range notExec {
		if !slices.Contains(all, p) {
			t.Errorf("notExec lists %s, which the unit structure no longer has", p)
		}
	}
	for _, f := range ExecFields {
		found := false
		for _, p := range all {
			if p == f.Path || strings.HasPrefix(p, f.Path+".") {
				found = true
			}
		}
		if !found {
			t.Errorf("ExecFields lists %s, which the unit structure does not have", f.Path)
		}
	}
}

func procUnit(proc map[string]any) core.Unit {
	return core.Unit{Metadata: core.Metadata{Name: "web"}, Spec: core.Spec{Provider: "process", Config: map[string]any{"process": proc}}}
}

func TestExecChanges(t *testing.T) {
	base := map[string]any{"command": []any{"/bin/sleep", "60"}, "cwd": "/tmp", "env": map[string]any{"PORT": 8080}}
	clone := func(m map[string]any) map[string]any {
		b, _ := json.Marshal(m)
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		return out
	}
	cur := procUnit(base)
	with := func(f func(p map[string]any)) core.Unit {
		p := clone(base)
		f(p)
		return procUnit(p)
	}
	withHealth := func(u core.Unit, h *core.HealthSpec) core.Unit { u.Spec.Health = h; return u }
	cmdCheck := &core.HealthSpec{Type: "cmd", Config: map[string]any{"command": []any{"/bin/true"}}}
	tcpCheck := &core.HealthSpec{Type: "tcp", Config: map[string]any{"port": 8080}}
	cases := []struct {
		name   string
		before *core.Unit
		after  core.Unit
		want   []string
	}{
		{"new process unit", nil, cur, []string{"spec.process.command", "spec.process.cwd", "spec.process.env"}},
		{"new docker unit", nil, core.Unit{Spec: core.Spec{Provider: "docker", Config: map[string]any{"docker": map[string]any{"container": "x"}}}}, nil},
		{"new unit with a cmd check", nil, withHealth(core.Unit{Spec: core.Spec{Provider: "docker", Config: map[string]any{"docker": map[string]any{"container": "x"}}}}, cmdCheck), []string{"spec.health.command"}},
		{"title only", &cur, func() core.Unit {
			u := procUnit(clone(base))
			u.Metadata.Title, u.Metadata.Group = "Web", "g"
			return u
		}(), nil},
		{"JSON round trip of YAML values", &cur, with(func(p map[string]any) {}), nil},
		{"restart policy", &cur, with(func(p map[string]any) { p["restart"] = map[string]any{"policy": "always"} }), nil},
		{"runner default written out", &cur, with(func(p map[string]any) { p["runner"] = "native" }), nil},
		{"empty cwd equals absent", &cur, with(func(p map[string]any) { p["env_file"] = "" }), nil},
		{"command", &cur, with(func(p map[string]any) { p["command"] = []any{"/usr/bin/curl", "x"} }), []string{"spec.process.command"}},
		{"cwd", &cur, with(func(p map[string]any) { p["cwd"] = "/" }), []string{"spec.process.cwd"}},
		{"env", &cur, with(func(p map[string]any) { p["env"] = map[string]any{"PORT": "8081"} }), []string{"spec.process.env"}},
		{"env_file", &cur, with(func(p map[string]any) { p["env_file"] = ".env" }), []string{"spec.process.env_file"}},
		{"runtime", &cur, with(func(p map[string]any) { p["runtime"] = map[string]any{"type": "shell-login"} }), []string{"spec.process.runtime"}},
		{"runner", &cur, with(func(p map[string]any) { p["runner"] = "other" }), []string{"spec.process.runner"}},
		{"add a cmd check", &cur, withHealth(procUnit(clone(base)), cmdCheck), []string{"spec.health.command"}},
		{"add a tcp check", &cur, withHealth(procUnit(clone(base)), tcpCheck), nil},
		{"malformed process section", &cur, core.Unit{Spec: core.Spec{Provider: "process", Config: map[string]any{"process": "x"}}}, []string{"spec.process.command", "spec.process.cwd", "spec.process.env", "spec.process.env_file", "spec.process.runtime", "spec.process.runner"}},
	}
	for _, c := range cases {
		if got := ExecChanges(c.before, c.after); !slices.Equal(got, c.want) {
			t.Errorf("%s: ExecChanges = %v, want %v", c.name, got, c.want)
		}
	}
	// The interval of an existing cmd check is not an execution field.
	withCmd := withHealth(procUnit(clone(base)), cmdCheck)
	slower := withHealth(procUnit(clone(base)), &core.HealthSpec{Type: "cmd", Interval: core.Duration(60e9), Config: map[string]any{"command": []any{"/bin/true"}}})
	if got := ExecChanges(&withCmd, slower); got != nil {
		t.Errorf("interval of a cmd check: %v", got)
	}
}
