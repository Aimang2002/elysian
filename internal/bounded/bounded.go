// Package bounded provides an in-memory table with a size bound (SPEC-0013
// A4): every table that grows with what clients send (per source address,
// per principal, per plan) keeps at most Max entries; inserting one more
// drops the entry that was used least recently. The evictions are counted
// so that the owner can log them as one warning, never one line per entry.
package bounded

import "container/list"

// Map is a map with at most Max entries, ordered by last use. It is not
// safe for concurrent use: the owner guards it with its own lock.
type Map[K comparable, V any] struct {
	max     int
	items   map[K]*list.Element
	order   *list.List // front: least recently used
	evicted int
}

type entry[K comparable, V any] struct {
	key K
	val V
}

// New returns an empty map holding at most limit entries (at least 1).
func New[K comparable, V any](limit int) *Map[K, V] {
	return &Map[K, V]{max: max(1, limit), items: map[K]*list.Element{}, order: list.New()}
}

// Max is the bound.
func (m *Map[K, V]) Max() int { return m.max }

// Len is the number of entries.
func (m *Map[K, V]) Len() int { return len(m.items) }

// Get returns the value of k without changing its place.
func (m *Map[K, V]) Get(k K) (V, bool) {
	if e, ok := m.items[k]; ok {
		return e.Value.(*entry[K, V]).val, true
	}
	var zero V
	return zero, false
}

// Touch marks k as used now.
func (m *Map[K, V]) Touch(k K) {
	if e, ok := m.items[k]; ok {
		m.order.MoveToBack(e)
	}
}

// Put sets k to v and marks it as used now. When that adds an entry beyond
// the bound, the least recently used entry is dropped and returned
// (dropped is false when nothing was dropped).
func (m *Map[K, V]) Put(k K, v V) (oldKey K, oldVal V, dropped bool) {
	if e, ok := m.items[k]; ok {
		e.Value.(*entry[K, V]).val = v
		m.order.MoveToBack(e)
		return oldKey, oldVal, false
	}
	m.items[k] = m.order.PushBack(&entry[K, V]{key: k, val: v})
	if len(m.items) <= m.max {
		return oldKey, oldVal, false
	}
	front := m.order.Front()
	old := front.Value.(*entry[K, V])
	m.order.Remove(front)
	delete(m.items, old.key)
	m.evicted++
	return old.key, old.val, true
}

// Delete removes k.
func (m *Map[K, V]) Delete(k K) {
	if e, ok := m.items[k]; ok {
		m.order.Remove(e)
		delete(m.items, k)
	}
}

// Oldest returns the least recently used entry.
func (m *Map[K, V]) Oldest() (K, V, bool) {
	if f := m.order.Front(); f != nil {
		e := f.Value.(*entry[K, V])
		return e.key, e.val, true
	}
	var k K
	var v V
	return k, v, false
}

// Range calls fn for each entry from the least to the most recently used
// until fn returns false. fn may Delete the entry it is given.
func (m *Map[K, V]) Range(fn func(k K, v V) bool) {
	for e := m.order.Front(); e != nil; {
		next := e.Next()
		en := e.Value.(*entry[K, V])
		if !fn(en.key, en.val) {
			return
		}
		e = next
	}
}

// TakeEvicted returns how many entries the bound dropped since the last
// call.
func (m *Map[K, V]) TakeEvicted() int {
	n := m.evicted
	m.evicted = 0
	return n
}
