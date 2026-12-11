package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/redact"
)

// Secrets of service definitions (SPEC-0013 B1). The values of `env`
// and the secret arguments of commands (a process section's `command`, a
// cmd health check's `command`, a systemd unit's `exec_start` attribute)
// are shown as they are only to principals holding units:exec, which only
// people do. Everyone else (tokens, agents, a viewer) gets
// {"KEY": "<redacted>"} and the command with its secret arguments
// replaced. The cleaning is applied to every JSON response and SSE event
// of such a principal by one function, cleanSecrets, so a unit document
// is cleaned wherever it appears: units, jobs (spec, spec_before, steps),
// approvals, audit details, discovered objects, diagnoses, events, and
// through them the MCP tools. env_file is a path; its content is never
// returned by any endpoint.

// holdsExec reports whether the request's principal holds units:exec
// (cached per request).
func (s *Server) holdsExec(r *http.Request) bool {
	info := infoFrom(r.Context())
	if info.execOK != nil {
		return *info.execOK
	}
	ok := false
	if !info.principal.IsZero() {
		d, err := s.d.Policy.Decide(r.Context(), core.PolicyRequest{Principal: info.principal, Action: "units.read",
			Permission: core.PermUnitsExec, Risk: core.RiskR0, Source: info.clientIP})
		ok = err == nil && d.Effect == core.EffectAllow
	}
	info.execOK = &ok
	return ok
}

// secretFilter marks a response whose JSON (writeJSON, SSE events) must
// not carry definition secrets. It only wraps; writing is unchanged.
type secretFilter struct {
	http.ResponseWriter
	red *redact.Redactor
}

func (f *secretFilter) Flush() {
	if fl, ok := f.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (f *secretFilter) Unwrap() http.ResponseWriter { return f.ResponseWriter }

// hideSecrets is the route stage that marks the responses of principals
// without units:exec.
func (s *Server) hideSecrets(_ *route, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.holdsExec(r) {
			w = &secretFilter{ResponseWriter: w, red: s.d.Redactor}
		}
		next.ServeHTTP(w, r)
	})
}

// filterOf finds the secret filter in w's chain of wrappers.
func filterOf(w http.ResponseWriter) (*secretFilter, bool) {
	for w != nil {
		if f, ok := w.(*secretFilter); ok {
			return f, true
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil, false
		}
		w = u.Unwrap()
	}
	return nil, false
}

// cleanFor returns v as w may send it: cleaned when w is marked.
func cleanFor(w http.ResponseWriter, v any) any {
	if f, ok := filterOf(w); ok {
		return cleanSecrets(f.red, v)
	}
	return v
}

// cleanSecrets returns v with the definition secrets replaced, as a JSON
// value. A value that contains no unit document and no exec_start is
// returned as it is.
func cleanSecrets(red *redact.Redactor, v any) any {
	raw, err := json.Marshal(v)
	if err != nil || (!bytes.Contains(raw, []byte(`"spec"`)) && !bytes.Contains(raw, []byte(`"exec_start"`))) {
		return v
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return v
	}
	cleanValue(red, doc)
	return doc
}

// cleanValue walks a decoded JSON value: the spec of every unit document
// ("spec" holding "provider") and every exec_start attribute.
func cleanValue(red *redact.Redactor, v any) {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			switch k {
			case "spec":
				if spec, ok := x.(map[string]any); ok {
					if _, isUnit := spec["provider"].(string); isUnit {
						cleanSpec(red, spec)
					}
				}
			case "exec_start":
				if line, ok := x.(string); ok {
					t[k] = red.CommandLine(line)
					continue
				}
			}
			cleanValue(red, x)
		}
	case []any:
		for _, x := range t {
			cleanValue(red, x)
		}
	}
}

// cleanSpec replaces, in every section of a unit spec (the provider's
// section, health), the values of env and the secret arguments of command.
func cleanSpec(red *redact.Redactor, spec map[string]any) {
	for _, x := range spec {
		sec, ok := x.(map[string]any)
		if !ok {
			continue
		}
		if env, ok := sec["env"].(map[string]any); ok {
			clean := make(map[string]any, len(env))
			for k := range env {
				clean[k] = redact.Mark
			}
			sec["env"] = clean
		}
		if args, ok := stringList(sec["command"]); ok {
			out := make([]any, 0, len(args))
			for _, a := range red.Args(args) {
				out = append(out, a)
			}
			sec["command"] = out
		} else if line, ok := sec["command"].(string); ok {
			sec["command"] = red.CommandLine(line)
		}
	}
}

// stringList returns a JSON list of strings as []string.
func stringList(v any) ([]string, bool) {
	list, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(list))
	for _, x := range list {
		s, ok := x.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// restoreSecrets puts the current values back into a definition sent by a
// principal without units:exec where it carries what that principal was
// shown: an env value of <redacted> for a key the unit has, and a command
// equal to the current one as cleaned. A client can then send a unit it
// read back with another field changed; anything else it changes in these
// fields still needs units:exec (SPEC-0012).
func restoreSecrets(red *redact.Redactor, before core.Unit, after *core.Unit) {
	for name, x := range after.Spec.Config {
		sec, ok := x.(map[string]any)
		if !ok {
			continue
		}
		old, _ := before.Spec.Config[name].(map[string]any)
		after.Spec.Config[name] = restoreSection(red, old, sec)
	}
	if after.Spec.Health != nil && before.Spec.Health != nil {
		after.Spec.Health.Config = restoreSection(red, before.Spec.Health.Config, after.Spec.Health.Config)
	}
}

func restoreSection(red *redact.Redactor, old, sec map[string]any) map[string]any {
	if old == nil || sec == nil {
		return sec
	}
	out := make(map[string]any, len(sec))
	for k, v := range sec {
		out[k] = v
	}
	if env, ok := sec["env"].(map[string]any); ok {
		if oldEnv, ok := old["env"].(map[string]any); ok {
			next := make(map[string]any, len(env))
			for k, v := range env {
				if v == redact.Mark {
					if prev, ok := oldEnv[k]; ok {
						v = prev
					}
				}
				next[k] = v
			}
			out["env"] = next
		}
	}
	if args, ok := stringList(sec["command"]); ok {
		if prev, ok := stringList(old["command"]); ok && slices.Equal(args, red.Args(prev)) {
			out["command"] = old["command"]
		}
	}
	return out
}
