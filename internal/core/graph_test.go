package core

import (
	"reflect"
	"testing"
)

func TestFindCycle(t *testing.T) {
	cases := []struct {
		name string
		deps map[string][]string
		want []string
	}{
		{"acyclic", map[string][]string{"a": {"b"}, "b": {"c"}, "c": nil}, nil},
		{"two", map[string][]string{"a": {"b"}, "b": {"a"}}, []string{"a", "b", "a"}},
		{"self", map[string][]string{"a": {"a"}}, []string{"a", "a"}},
		{"three", map[string][]string{"a": {"b"}, "b": {"c"}, "c": {"a"}, "d": {"a"}}, []string{"a", "b", "c", "a"}},
		{"unknown edge ignored", map[string][]string{"a": {"zzz"}}, nil},
	}
	for _, c := range cases {
		if got := FindCycle(c.deps); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: FindCycle = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestTopoLayers(t *testing.T) {
	deps := map[string][]string{"web": {"api"}, "api": {"db", "cache"}, "db": nil, "cache": nil, "other": nil}
	layers, cyc := TopoLayers([]string{"web", "api", "db", "cache", "other"}, deps)
	want := [][]string{{"cache", "db", "other"}, {"api"}, {"web"}}
	if cyc != nil || !reflect.DeepEqual(layers, want) {
		t.Fatalf("layers %v cycle %v", layers, cyc)
	}
	// Only edges inside the node set count.
	layers, _ = TopoLayers([]string{"web", "db"}, deps)
	if !reflect.DeepEqual(layers, [][]string{{"db", "web"}}) {
		t.Fatalf("subset layers %v", layers)
	}
	_, cyc = TopoLayers([]string{"a", "b", "c"}, map[string][]string{"a": {"b"}, "b": {"c"}, "c": {"a"}})
	if len(cyc) != 4 {
		t.Fatalf("cycle %v", cyc)
	}
	_, cyc = TopoLayers([]string{"a"}, map[string][]string{"a": {"a"}})
	if !reflect.DeepEqual(cyc, []string{"a", "a"}) {
		t.Fatalf("self cycle %v", cyc)
	}
}

func TestDependencyName(t *testing.T) {
	if DependencyName(Dependency{Unit: "local/process/db"}) != "db" || DependencyName(Dependency{Unit: "db"}) != "db" {
		t.Fatal("DependencyName")
	}
}
