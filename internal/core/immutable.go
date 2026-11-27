package core

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
)

// ImmutablePaths lists the fields a JSON Schema marks x-ops-immutable, as
// dotted paths relative to the schema's root object (for a provider
// schema: "docker.container"). It follows nested "properties" only.
func ImmutablePaths(schema []byte) []string {
	var root map[string]any
	if json.Unmarshal(schema, &root) != nil {
		return nil
	}
	var out []string
	var walk func(node map[string]any, prefix string)
	walk = func(node map[string]any, prefix string) {
		props, _ := node["properties"].(map[string]any)
		for name, raw := range props {
			child, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			path := name
			if prefix != "" {
				path = prefix + "." + name
			}
			if b, _ := child["x-ops-immutable"].(bool); b {
				out = append(out, path)
			}
			walk(child, path)
		}
	}
	walk(root, "")
	sort.Strings(out)
	return out
}

// valueAt returns the value at a dotted path of generic data.
func valueAt(data map[string]any, path string) any {
	var cur any = data
	for _, p := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[p]
	}
	return cur
}

// ChangedImmutable returns the first immutable field (a path of
// ImmutablePaths, prefixed with "spec.") whose value differs between the
// provider sections of before and after, or "" when none does. A
// different provider is reported as "spec.provider".
func ChangedImmutable(before, after Unit, providerSchema []byte) string {
	if before.Spec.Provider != after.Spec.Provider {
		return "spec.provider"
	}
	for _, p := range ImmutablePaths(providerSchema) {
		if !reflect.DeepEqual(valueAt(before.Spec.Config, p), valueAt(after.Spec.Config, p)) {
			return "spec." + p
		}
	}
	return ""
}
