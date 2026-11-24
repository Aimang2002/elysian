package core

import (
	"sort"
	"sync"
)

// Registry holds named implementations of one extension point (providers,
// probes, log sources, notifiers, ...). Registries are plain values created
// by the composition root; there is no package-level registration, so adding
// an implementation never requires changing this package.
type Registry[T any] struct {
	kind  string
	mu    sync.RWMutex
	items map[string]T
}

// NewRegistry creates an empty registry; kind names the extension point in
// error messages ("provider", "probe", ...).
func NewRegistry[T any](kind string) *Registry[T] {
	return &Registry[T]{kind: kind, items: map[string]T{}}
}

// Kind returns the extension point name.
func (r *Registry[T]) Kind() string { return r.kind }

// Register adds an implementation. Names are unique; registering a name twice
// returns an already_exists error.
func (r *Registry[T]) Register(name string, impl T) error {
	if name == "" {
		return Errorf(CodeInvalidArgument, "%s registry: empty name", r.kind)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.items[name]; ok {
		return Errorf(CodeAlreadyExists, "%s %q is already registered", r.kind, name)
	}
	r.items[name] = impl
	return nil
}

// Get returns the implementation registered under name.
func (r *Registry[T]) Get(name string) (T, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.items[name]
	return v, ok
}

// Lookup is Get with a not_found error.
func (r *Registry[T]) Lookup(name string) (T, error) {
	v, ok := r.Get(name)
	if !ok {
		return v, Errorf(CodeNotFound, "unknown %s %q", r.kind, name).WithDetail("known", r.Names())
	}
	return v, nil
}

// Names returns the registered names in sorted order.
func (r *Registry[T]) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.items))
	for n := range r.items {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Len returns the number of registered implementations.
func (r *Registry[T]) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.items)
}
