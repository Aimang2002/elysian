package core

import (
	"sort"
	"strings"
)

// DependencyName returns the unit name a depends_on entry refers to. Entries
// may name a unit ("db") or give its full id ("local/process/db").
func DependencyName(d Dependency) string {
	if strings.Contains(d.Unit, "/") {
		if id, err := ParseUnitID(d.Unit); err == nil {
			return id.Name
		}
	}
	return d.Unit
}

// DependencyMap returns name -> names it depends on for the given units.
func DependencyMap(units []Unit) map[string][]string {
	m := make(map[string][]string, len(units))
	for _, u := range units {
		deps := make([]string, 0, len(u.Spec.DependsOn))
		for _, d := range u.Spec.DependsOn {
			deps = append(deps, DependencyName(d))
		}
		m[u.Metadata.Name] = deps
	}
	return m
}

// FindCycle returns one dependency cycle as a path whose first and last
// elements are equal ("a", "b", "a"), or nil when the graph is acyclic.
// Edges to unknown nodes are ignored.
func FindCycle(deps map[string][]string) []string {
	const (
		white = iota
		grey
		black
	)
	color := map[string]int{}
	var stack []string
	var cycle []string
	var visit func(n string) bool
	visit = func(n string) bool {
		color[n] = grey
		stack = append(stack, n)
		next := append([]string(nil), deps[n]...)
		sort.Strings(next)
		for _, m := range next {
			if _, known := deps[m]; !known {
				continue
			}
			switch color[m] {
			case grey:
				for i, s := range stack {
					if s == m {
						cycle = append(append([]string(nil), stack[i:]...), m)
						return true
					}
				}
			case white:
				if visit(m) {
					return true
				}
			}
		}
		stack = stack[:len(stack)-1]
		color[n] = black
		return false
	}
	names := make([]string, 0, len(deps))
	for n := range deps {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if color[n] == white && visit(n) {
			return cycle
		}
	}
	return nil
}

// TopoLayers orders nodes so that every node comes after the nodes it
// depends on. Nodes in the same layer do not depend on each other and can
// run in parallel. Only edges between members of nodes are considered.
// When the subgraph has a cycle, layers is nil and cycle describes it.
func TopoLayers(nodes []string, deps map[string][]string) (layers [][]string, cycle []string) {
	in := map[string]bool{}
	for _, n := range nodes {
		in[n] = true
	}
	sub := map[string][]string{}
	indeg := map[string]int{}
	for n := range in {
		indeg[n] += 0
		for _, d := range deps[n] {
			if in[d] && d != n {
				sub[n] = append(sub[n], d)
				indeg[n]++
			} else if d == n {
				return nil, []string{n, n}
			}
		}
	}
	dependents := map[string][]string{}
	for n, ds := range sub {
		for _, d := range ds {
			dependents[d] = append(dependents[d], n)
		}
	}
	done := 0
	for done < len(in) {
		var layer []string
		for n, deg := range indeg {
			if deg == 0 {
				layer = append(layer, n)
			}
		}
		if len(layer) == 0 {
			rest := map[string][]string{}
			for n := range indeg {
				rest[n] = sub[n]
			}
			return nil, FindCycle(rest)
		}
		sort.Strings(layer)
		for _, n := range layer {
			delete(indeg, n)
			for _, m := range dependents[n] {
				indeg[m]--
			}
		}
		done += len(layer)
		layers = append(layers, layer)
	}
	return layers, nil
}
