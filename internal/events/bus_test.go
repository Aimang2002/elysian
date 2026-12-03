package events

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

func TestPublishAssignsMonotonicIDs(t *testing.T) {
	b := NewBus(core.SystemClock{}, 41, nil)
	s := b.Subscribe("t", 10, nil)
	defer s.Close()
	e1 := b.Publish(core.Event{Type: core.EventJobStarted})
	e2 := b.Publish(core.Event{Type: core.EventJobFinished})
	if e1.ID != 42 || e2.ID != 43 || e1.Version != core.EventVersion || e1.Time.IsZero() {
		t.Fatalf("ids %d %d, %+v", e1.ID, e2.ID, e1)
	}
	if got := <-s.C(); got.ID != 42 {
		t.Fatalf("got %d", got.ID)
	}
}

func TestFilter(t *testing.T) {
	b := NewBus(core.SystemClock{}, 0, nil)
	s := b.Subscribe("t", 10, TypeFilter(core.EventJobFinished))
	defer s.Close()
	b.Publish(core.Event{Type: core.EventJobStarted})
	b.Publish(core.Event{Type: core.EventJobFinished})
	select {
	case ev := <-s.C():
		if ev.Type != core.EventJobFinished {
			t.Fatalf("got %s", ev.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("no event")
	}
	select {
	case ev := <-s.C():
		t.Fatalf("unexpected %s", ev.Type)
	default:
	}
}

func TestSlowSubscriberDoesNotBlockPublisher(t *testing.T) {
	b := NewBus(core.SystemClock{}, 0, nil)
	slow := b.Subscribe("slow", 1, nil)
	defer slow.Close()
	fast := b.Subscribe("fast", 1000, nil)
	defer fast.Close()
	done := make(chan struct{})
	go func() {
		for i := 0; i < 500; i++ {
			b.Publish(core.Event{Type: core.EventUnitPhaseChanged})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("publisher blocked by a slow subscriber")
	}
	if slow.Dropped() != 499 {
		t.Fatalf("slow dropped %d, want 499", slow.Dropped())
	}
	if fast.Dropped() != 0 || len(fast.C()) != 500 {
		t.Fatalf("fast dropped %d, buffered %d", fast.Dropped(), len(fast.C()))
	}
}

func TestCloseIsIdempotentAndConcurrentSafe(t *testing.T) {
	b := NewBus(core.SystemClock{}, 0, nil)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		s := b.Subscribe("s", 1, nil)
		wg.Add(2)
		go func() { defer wg.Done(); b.Publish(core.Event{Type: core.EventJobStarted}) }()
		go func() { defer wg.Done(); s.Close(); s.Close() }()
	}
	wg.Wait()
}

type memLog struct {
	mu     sync.Mutex
	events []core.Event
}

func (m *memLog) AppendEvents(_ context.Context, evs []core.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, evs...)
	return nil
}
func (m *memLog) ListEvents(context.Context, core.EventQuery) ([]core.Event, error) { return nil, nil }
func (m *memLog) LastEventID(context.Context) (uint64, error)                       { return 0, nil }
func (m *memLog) CountEvents(context.Context, core.EventQuery) (int, error)         { return 0, nil }

func TestRecorderPersistsAndFlushesOnStop(t *testing.T) {
	b := NewBus(core.SystemClock{}, 0, nil)
	store := &memLog{}
	r := NewRecorder(b, store, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	for i := 0; i < 1000; i++ {
		b.Publish(core.Event{Type: core.EventUnitSyncChanged})
	}
	cancel()
	<-done
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.events) != 1000 {
		t.Fatalf("persisted %d, want 1000", len(store.events))
	}
}
