package bounded

import (
	"fmt"
	"testing"
)

func TestMapBound(t *testing.T) {
	m := New[string, int](3)
	for i := range 3 {
		if _, _, dropped := m.Put(fmt.Sprint(i), i); dropped {
			t.Fatal("dropped below the bound")
		}
	}
	m.Touch("0") // 1 is now the least recently used
	k, v, dropped := m.Put("3", 3)
	if !dropped || k != "1" || v != 1 {
		t.Fatalf("dropped %v %q %d, want 1", dropped, k, v)
	}
	if _, ok := m.Get("1"); ok || m.Len() != 3 {
		t.Fatalf("len %d", m.Len())
	}
	// Updating an entry neither grows the map nor drops one.
	if _, _, dropped := m.Put("0", 10); dropped || m.Len() != 3 {
		t.Fatal("update dropped an entry")
	}
	if k, _, _ := m.Oldest(); k != "2" {
		t.Fatalf("oldest %q", k)
	}
	var seen []string
	m.Range(func(k string, _ int) bool {
		seen = append(seen, k)
		m.Delete(k)
		return true
	})
	if fmt.Sprint(seen) != "[2 3 0]" || m.Len() != 0 {
		t.Fatalf("range %v len %d", seen, m.Len())
	}
	if n := m.TakeEvicted(); n != 1 {
		t.Fatalf("evicted %d", n)
	}
	if n := m.TakeEvicted(); n != 0 {
		t.Fatalf("evicted again %d", n)
	}
}

// TestMapMany: 100 000 distinct keys never take the map past its bound.
func TestMapMany(t *testing.T) {
	m := New[string, *int](1000)
	for i := range 100_000 {
		v := i
		m.Put(fmt.Sprintf("10.%d.%d.%d", i>>16, (i>>8)&255, i&255), &v)
		if m.Len() > 1000 {
			t.Fatalf("len %d at %d", m.Len(), i)
		}
	}
	if n := m.TakeEvicted(); n != 99_000 {
		t.Fatalf("evicted %d", n)
	}
}
