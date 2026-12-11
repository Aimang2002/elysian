package registry

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"

	"github.com/Aimang2002/elysian/internal/core"
)

// ExecField is one field of a unit document that decides what the panel
// executes, or in which environment and as what (SPEC-0012 3.1). Path is
// the field's path from the document root, as validation errors name it.
type ExecField struct {
	Path string
	// Default is the value the field has when it is absent (nil: none);
	// writing the default out is not a change.
	Default any
}

// ExecFields is the list of execution fields (SPEC-0012 3.1), kept in one
// place so that it can be reviewed at a glance. Changing any of them, or
// creating a unit that has any, needs units:exec, which only a person
// holds: managed processes run as the panel's own system user, so whoever
// decides what runs owns the panel.
//
// Every field of the unit structure was reviewed (TestExecFieldsReviewed
// lists the others and why they are not here):
//   - spec.process: command, cwd, env, env_file, runtime (the interpreter
//     presets: python-venv, shell-login) and runner (how the process is
//     launched; there is no user or group field). type, restart, stop and
//     logs only tune how the defined command is supervised.
//   - spec.health: command and cwd of a cmd probe (the panel runs it);
//     tcp and http probes only connect.
//   - docker.container and systemd.scope/unit name objects a person
//     created on the machine; the panel starts and stops them as they are
//     and cannot change what they run, like adopting them.
var ExecFields = []ExecField{
	{Path: "spec.process.command"},
	{Path: "spec.process.cwd"},
	{Path: "spec.process.env"},
	{Path: "spec.process.env_file"},
	{Path: "spec.process.runtime"},
	{Path: "spec.process.runner", Default: "native"},
	{Path: "spec.health.command"},
	{Path: "spec.health.cwd"},
}

// ExecChanges lists the execution fields whose value differs between
// before (nil: the unit is new) and after, in ExecFields order. Values are
// compared as JSON, so a spec read from YAML and the same spec sent back as
// JSON are equal; an empty value (null, "", [], {}) is the same as an
// absent field.
func ExecChanges(before *core.Unit, after core.Unit) []string {
	var out []string
	a := execDoc(&after)
	b := execDoc(before)
	for _, f := range ExecFields {
		if !sameValue(lookup(b, f), lookup(a, f)) {
			out = append(out, f.Path)
		}
	}
	return out
}

// execDoc is the part of a unit the execution fields live in, as plain
// maps ("spec" -> provider sections and "health").
func execDoc(u *core.Unit) map[string]any {
	if u == nil {
		return nil
	}
	spec := map[string]any{}
	for k, v := range u.Spec.Config {
		spec[k] = v
	}
	if h := u.Spec.Health; h != nil {
		health := map[string]any{}
		for k, v := range h.Config {
			health[k] = v
		}
		spec["health"] = health
	}
	return map[string]any{"spec": spec}
}

// lookup returns the value at f.Path (its default when absent). A part of
// the path that is not a mapping yields that part itself, so a malformed
// section still counts as a change.
func lookup(doc map[string]any, f ExecField) any {
	var cur any = doc
	for _, part := range strings.Split(f.Path, ".") {
		if cur == nil {
			break
		}
		m, ok := cur.(map[string]any)
		if !ok {
			return cur
		}
		cur = m[part]
	}
	if empty(cur) {
		return f.Default
	}
	return cur
}

func empty(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.String, reflect.Slice, reflect.Map, reflect.Array:
		return rv.Len() == 0
	}
	return false
}

func sameValue(a, b any) bool {
	if empty(a) && empty(b) {
		return true
	}
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		// Not comparable as JSON: treat as changed (fail closed).
		return false
	}
	return bytes.Equal(ja, jb)
}
