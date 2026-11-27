package core

import (
	"reflect"
	"testing"
)

func TestImmutablePaths(t *testing.T) {
	schema := `{"properties": {"docker": {"type": "object", "properties": {
		"container": {"type": "string", "x-ops-immutable": true},
		"other": {"type": "string"},
		"deep": {"type": "object", "x-ops-immutable": false, "properties": {"id": {"x-ops-immutable": true}}}}}}}`
	if got := ImmutablePaths([]byte(schema)); !reflect.DeepEqual(got, []string{"docker.container", "docker.deep.id"}) {
		t.Fatalf("got %v", got)
	}
	if ImmutablePaths([]byte("not json")) != nil {
		t.Fatal("bad schema")
	}
	mk := func(provider string, cfg map[string]any) Unit {
		return Unit{Spec: Spec{Provider: provider, Config: cfg}}
	}
	a := mk("docker", map[string]any{"docker": map[string]any{"container": "a", "other": "x"}})
	cases := []struct {
		after Unit
		want  string
	}{
		{mk("docker", map[string]any{"docker": map[string]any{"container": "a", "other": "y"}}), ""},
		{mk("docker", map[string]any{"docker": map[string]any{"container": "b"}}), "spec.docker.container"},
		{mk("docker", map[string]any{}), "spec.docker.container"},
		{mk("process", map[string]any{}), "spec.provider"},
	}
	for _, c := range cases {
		if got := ChangedImmutable(a, c.after, []byte(schema)); got != c.want {
			t.Errorf("%v: got %q, want %q", c.after, got, c.want)
		}
	}
}
