package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

// Tool is one MCP tool: one operation of api/openapi.yaml (SPEC-0007 3.5,
// ADR-0016). The tool set is generated at build time (go generate) into
// tools.json and embedded; TestToolsUpToDate keeps it in step with the
// OpenAPI document.
type Tool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Method      string `json:"method"`
	Path        string `json:"path"`
	Permission  string `json:"permission"`
	Risk        string `json:"risk"`
	// Mutating tools need a reason; DryRun ones plan first (dry_run) and
	// execute with the plan's id (plan_id).
	Mutating bool `json:"mutating,omitempty"`
	DryRun   bool `json:"dry_run,omitempty"`
	// UnitPath: the path names a unit as {node}/{provider}/{name}; the
	// tool takes one "unit" argument instead.
	UnitPath    bool     `json:"unit_path,omitempty"`
	PathParams  []string `json:"path_params,omitempty"`
	QueryParams []string `json:"query_params,omitempty"`
	// HasBody: the operation takes a JSON body (the "body" argument);
	// ReasonInQuery / ReasonInBody say where the reason goes.
	HasBody       bool           `json:"has_body,omitempty"`
	ReasonInQuery bool           `json:"reason_in_query,omitempty"`
	ReasonInBody  bool           `json:"reason_in_body,omitempty"`
	InputSchema   map[string]any `json:"input_schema"`
}

// Exclusion is an operation that is deliberately not a tool.
type Exclusion struct {
	Operation string `json:"operation"` // "METHOD /path"
	Why       string `json:"why"`
}

// Catalog is tools.json.
type Catalog struct {
	Tools    []Tool      `json:"tools"`
	Excluded []Exclusion `json:"excluded"`
}

// excluded decides which operations are not tools: the forbidden zone
// (only people do it, never through an AI), logging in and sessions
// (`elysian mcp` handles credentials itself), the event stream (SSE is not a
// tool call) and development endpoints.
func excluded(method, path, risk string) string {
	switch {
	case risk == "forbidden":
		return "forbidden zone: only a user, on the web page"
	case strings.HasPrefix(path, "/auth/"):
		return "authentication: handled by elysian mcp itself"
	case path == "/agents/session":
		return "sessions: elysian mcp opens and renews its own"
	case path == "/events/stream":
		return "event stream (SSE): not a request/response tool"
	case strings.HasPrefix(path, "/dev/"):
		return "development instances only"
	case path == "/healthz":
		return "liveness probe: not useful to an agent"
	}
	return ""
}

// snake turns an operationId into a tool name: getUnitDiagnosis →
// get_unit_diagnosis.
func snake(s string) string {
	var b strings.Builder
	for i, r := range s {
		if unicode.IsUpper(r) {
			if i > 0 {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

type doc struct {
	Paths      map[string]map[string]any `yaml:"paths"`
	Components struct {
		Schemas    map[string]any `yaml:"schemas"`
		Parameters map[string]any `yaml:"parameters"`
	} `yaml:"components"`
}

// Generate builds the catalog from the OpenAPI document.
func Generate(openapi []byte) ([]byte, error) {
	var d doc
	if err := yaml.Unmarshal(openapi, &d); err != nil {
		return nil, fmt.Errorf("parse openapi: %w", err)
	}
	cat := Catalog{Tools: []Tool{}, Excluded: []Exclusion{}}
	paths := make([]string, 0, len(d.Paths))
	for p := range d.Paths {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		item := d.Paths[p]
		shared := asList(item["parameters"])
		for _, m := range []string{"get", "put", "post", "delete", "patch"} {
			raw, ok := item[m].(map[string]any)
			if !ok {
				continue
			}
			method := strings.ToUpper(m)
			risk, _ := raw["x-ops-risk"].(string)
			if why := excluded(method, p, risk); why != "" {
				cat.Excluded = append(cat.Excluded, Exclusion{Operation: method + " " + p, Why: why})
				continue
			}
			t, err := d.tool(method, p, raw, shared)
			if err != nil {
				return nil, fmt.Errorf("%s %s: %w", method, p, err)
			}
			cat.Tools = append(cat.Tools, t)
		}
	}
	sort.Slice(cat.Tools, func(i, j int) bool { return cat.Tools[i].Name < cat.Tools[j].Name })
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(cat); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

func (d doc) param(v any) map[string]any {
	m, _ := v.(map[string]any)
	if ref, ok := m["$ref"].(string); ok {
		name := strings.TrimPrefix(ref, "#/components/parameters/")
		m, _ = d.Components.Parameters[name].(map[string]any)
	}
	return m
}

func (d doc) tool(method, path string, op map[string]any, shared []any) (Tool, error) {
	id, _ := op["operationId"].(string)
	if id == "" {
		return Tool{}, fmt.Errorf("no operationId")
	}
	t := Tool{Name: snake(id), Method: method, Path: path}
	t.Permission, _ = op["x-ops-permission"].(string)
	t.Risk, _ = op["x-ops-risk"].(string)
	// A change: anything but a read (POST /policy/explain is a read).
	t.Mutating = method != "GET" && t.Risk != "R0"
	props := map[string]any{}
	var required []string
	for _, pv := range append(append([]any{}, shared...), asList(op["parameters"])...) {
		p := d.param(pv)
		name, _ := p["name"].(string)
		in, _ := p["in"].(string)
		desc, _ := p["description"].(string)
		switch {
		case in == "header":
			continue
		case in == "path" && (name == "node" || name == "provider" || name == "name") && strings.HasPrefix(path, "/units/{node}/{provider}/{name}"):
			t.UnitPath = true
			continue
		case in == "path":
			t.PathParams = append(t.PathParams, name)
			props[name] = map[string]any{"type": "string"}
			required = append(required, name)
		case name == "dry_run":
			t.DryRun = true
		case name == "plan_id":
		case name == "reason":
			t.ReasonInQuery = true
		case name == "follow":
			// Following logs is a stream, not a tool call.
		default:
			t.QueryParams = append(t.QueryParams, name)
			s := d.inline(p["schema"], 0, map[string]bool{})
			if sm, ok := s.(map[string]any); ok && desc != "" {
				sm["description"] = desc
			}
			props[name] = s
		}
	}
	if t.UnitPath {
		props["unit"] = map[string]any{"type": "string", "description": "The unit id: node/provider/name, for example local/process/web."}
		required = append([]string{"unit"}, required...)
	}
	if rb, ok := op["requestBody"].(map[string]any); ok {
		content, _ := rb["content"].(map[string]any)
		if js, ok := content["application/json"].(map[string]any); ok {
			t.HasBody = true
			body := d.inline(js["schema"], 0, map[string]bool{})
			if bm, ok := body.(map[string]any); ok {
				if bp, ok := bm["properties"].(map[string]any); ok {
					if _, has := bp["reason"]; has {
						t.ReasonInBody = true
						delete(bp, "reason")
					}
					delete(bp, "dry_run")
					delete(bp, "plan_id")
				}
			}
			props["body"] = body
			if req, _ := rb["required"].(bool); req {
				required = append(required, "body")
			}
		}
	}
	if t.Mutating {
		props["reason"] = map[string]any{"type": "string", "maxLength": 500,
			"description": "Why you make this change, in one sentence; recorded in the audit."}
		required = append(required, "reason")
	}
	if t.DryRun {
		props["plan_id"] = map[string]any{"type": "string",
			"description": "Leave empty to plan first (a dry run that returns the plan and its id); call again with that id to execute it."}
	}
	schema := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		schema["required"] = required
	}
	t.InputSchema = schema
	summary, _ := op["summary"].(string)
	desc, _ := op["description"].(string)
	var sb strings.Builder
	sb.WriteString(summary)
	if desc = strings.TrimSpace(desc); desc != "" {
		sb.WriteString("\n\n" + desc)
	}
	fmt.Fprintf(&sb, "\n\nRisk %s, permission %s.", t.Risk, t.Permission)
	if t.DryRun {
		sb.WriteString(" Two steps: without plan_id this only plans (dry run) and returns plan.id; call again with plan_id to execute exactly that plan.")
	}
	if t.Mutating {
		sb.WriteString(" A reason is required.")
	}
	t.Description = sb.String()
	return t, nil
}

// inline resolves $refs into the schema (depth-limited, cycles cut) and
// drops the x- annotations.
func (d doc) inline(v any, depth int, seen map[string]bool) any {
	switch x := v.(type) {
	case map[string]any:
		if ref, ok := x["$ref"].(string); ok {
			name := strings.TrimPrefix(ref, "#/components/schemas/")
			if seen[name] || depth > 6 {
				return map[string]any{"type": "object", "description": "See " + name + " in the API description."}
			}
			seen2 := map[string]bool{name: true}
			for k := range seen {
				seen2[k] = true
			}
			return d.inline(d.Components.Schemas[name], depth+1, seen2)
		}
		out := map[string]any{}
		for k, val := range x {
			if strings.HasPrefix(k, "x-") {
				continue
			}
			out[k] = d.inline(val, depth+1, seen)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = d.inline(val, depth+1, seen)
		}
		return out
	}
	return v
}
