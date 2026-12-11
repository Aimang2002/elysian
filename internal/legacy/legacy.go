// Package legacy converts service definitions of the old Python manager
// (services.d/*.json) into unit specs. It only reads its input.
package legacy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Aimang2002/elysian/internal/core"
)

// Service is the old format.
type Service struct {
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	Command         []string        `json:"command"`
	Cwd             string          `json:"cwd"`
	Autostart       bool            `json:"autostart"`
	AdoptExisting   bool            `json:"adopt_existing"`
	ProcessMatch    string          `json:"process_match"`
	Restart         json.RawMessage `json:"restart"`
	RestartDelay    float64         `json:"restart_delay"`
	MaxRestartDelay float64         `json:"max_restart_delay"`
	StopTimeout     float64         `json:"stop_timeout"`
	LogFile         string          `json:"log_file"`
	Tags            []string        `json:"tags"`
	Healthcheck     map[string]any  `json:"healthcheck"`
}

// Result is one converted service.
type Result struct {
	Unit core.Unit
	// Notes explain what could not be carried over.
	Notes []string
	// Source is the input file name.
	Source string
}

var invalidName = regexp.MustCompile(`[^a-z0-9._-]+`)

// SanitizeName turns an old service name into a valid unit name.
func SanitizeName(n string) string {
	s := invalidName.ReplaceAllString(strings.ToLower(strings.TrimSpace(n)), "-")
	s = strings.Trim(s, "-._")
	if len(s) > 63 {
		s = s[:63]
	}
	return s
}

func seconds(v float64) string {
	return (time.Duration(v * float64(time.Second))).String()
}

// Convert converts one old service file.
func Convert(file string, data []byte, protected bool) (Result, error) {
	var svc Service
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&svc); err != nil {
		return Result{}, fmt.Errorf("%s: invalid JSON: %w", file, err)
	}
	if svc.Name == "" {
		svc.Name = strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	}
	name := SanitizeName(svc.Name)
	if name == "" {
		return Result{}, fmt.Errorf("%s: cannot derive a unit name from %q", file, svc.Name)
	}
	if len(svc.Command) == 0 {
		return Result{}, fmt.Errorf("%s: no command", file)
	}
	res := Result{Source: file}
	title := svc.Description
	if title == "" {
		title = svc.Name
	}
	policy := "always"
	if len(svc.Restart) > 0 {
		var b bool
		var s string
		switch {
		case json.Unmarshal(svc.Restart, &b) == nil:
			if !b {
				policy = "never"
			}
		case json.Unmarshal(svc.Restart, &s) == nil && (s == "always" || s == "on-failure" || s == "never"):
			policy = s
		default:
			res.Notes = append(res.Notes, fmt.Sprintf("restart value %s not understood; using always", string(svc.Restart)))
		}
	}
	restart := map[string]any{"policy": policy}
	if svc.RestartDelay > 0 {
		restart["delay"] = seconds(svc.RestartDelay)
	}
	if svc.MaxRestartDelay > 0 {
		restart["max_delay"] = seconds(svc.MaxRestartDelay)
	}
	process := map[string]any{"command": toAny(svc.Command), "restart": restart}
	if svc.Cwd != "" {
		process["cwd"] = svc.Cwd
	}
	if svc.StopTimeout > 0 {
		process["stop"] = map[string]any{"timeout": seconds(svc.StopTimeout)}
	}
	u := core.Unit{
		APIVersion: core.APIVersion, Kind: core.KindUnit,
		Metadata: core.Metadata{Name: name, Title: title, Tags: svc.Tags},
		Spec: core.Spec{Provider: "process", Enabled: svc.Autostart, Protected: protected,
			Config: map[string]any{"process": process}},
	}
	if name != svc.Name {
		res.Notes = append(res.Notes, fmt.Sprintf("name %q became %q", svc.Name, name))
	}
	if svc.LogFile != "" {
		res.Notes = append(res.Notes, fmt.Sprintf("log_file %q dropped: output now goes to $ELYSIAN_HOME/logs/%s.log with rotation", svc.LogFile, name))
	}
	if svc.AdoptExisting || svc.ProcessMatch != "" {
		res.Notes = append(res.Notes, "adopt_existing/process_match dropped: taking over a process started by the old manager is not supported in M0 (migration step 5)")
	}
	if len(svc.Healthcheck) > 0 {
		h, note := convertHealth(svc.Healthcheck)
		if h != nil {
			u.Spec.Health = h
		}
		if note != "" {
			res.Notes = append(res.Notes, note)
		}
	}
	res.Unit = u
	return res, nil
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

func convertHealth(h map[string]any) (*core.HealthSpec, string) {
	typ, _ := h["type"].(string)
	switch typ {
	case "tcp":
		if port, ok := h["port"].(float64); ok {
			cfg := map[string]any{"port": int(port)}
			if host, ok := h["host"].(string); ok {
				cfg["host"] = host
			}
			return &core.HealthSpec{Type: "tcp", Config: cfg}, ""
		}
	case "http":
		if url, ok := h["url"].(string); ok {
			return &core.HealthSpec{Type: "http", Config: map[string]any{"url": url}}, ""
		}
	}
	return nil, fmt.Sprintf("healthcheck type %q dropped: process liveness is the unit's phase; configure a tcp, http or cmd probe if needed", typ)
}

// Render produces the YAML file content with a header comment.
func Render(r Result) ([]byte, error) {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "# Imported from %s by `elysian import-legacy`.\n", filepath.Base(r.Source))
	notes := append([]string(nil), r.Notes...)
	sort.Strings(notes)
	for _, n := range notes {
		fmt.Fprintf(&buf, "# note: %s\n", n)
	}
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&r.Unit); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
