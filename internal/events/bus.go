// Package events implements the in-process event bus and the subscriber
// that persists events to the state store.
package events

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// Filter selects the events a subscription receives; nil accepts all.
type Filter func(core.Event) bool

// TypeFilter accepts only the listed event types.
func TypeFilter(types ...core.EventType) Filter {
	set := map[core.EventType]bool{}
	for _, t := range types {
		set[t] = true
	}
	return func(e core.Event) bool { return set[e.Type] }
}

// Bus is an in-process publish/subscribe bus. Publish never blocks: each
// subscription has a bounded buffer and a subscriber that falls behind
// loses events (counted in Dropped) instead of slowing down publishers.
type Bus struct {
	clock core.Clock
	log   *slog.Logger

	mu   sync.Mutex
	seq  uint64
	subs map[*Subscription]struct{}
}

// NewBus creates a bus whose event ids continue after lastID (the highest
// persisted id), so ids stay monotonic across manager restarts.
func NewBus(clock core.Clock, lastID uint64, log *slog.Logger) *Bus {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Bus{clock: clock, log: log, seq: lastID, subs: map[*Subscription]struct{}{}}
}

// Subscription receives events on C until Close is called.
type Subscription struct {
	name    string
	filter  Filter
	ch      chan core.Event
	bus     *Bus
	dropped atomic.Uint64
	closed  bool // guarded by bus.mu
}

// C returns the delivery channel. It is closed by Close.
func (s *Subscription) C() <-chan core.Event { return s.ch }

// Dropped returns how many events were discarded because the buffer was
// full. A subscriber that sees this grow should resynchronize its state.
func (s *Subscription) Dropped() uint64 { return s.dropped.Load() }

// Close unsubscribes and closes C. It is safe to call more than once.
func (s *Subscription) Close() {
	s.bus.mu.Lock()
	defer s.bus.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	delete(s.bus.subs, s)
	close(s.ch)
}

// Subscribe registers a subscriber with the given buffer size.
func (b *Bus) Subscribe(name string, buffer int, f Filter) *Subscription {
	if buffer <= 0 {
		buffer = 64
	}
	s := &Subscription{name: name, filter: f, ch: make(chan core.Event, buffer), bus: b}
	b.mu.Lock()
	b.subs[s] = struct{}{}
	b.mu.Unlock()
	return s
}

// Publish assigns the event its id, version and time (unless set) and
// delivers it to every matching subscription without blocking. It returns
// the published event.
func (b *Bus) Publish(ev core.Event) core.Event {
	if ev.Version == 0 {
		ev.Version = core.EventVersion
	}
	if ev.Time.IsZero() {
		ev.Time = b.clock.Now()
	}
	b.mu.Lock()
	b.seq++
	ev.ID = b.seq
	var lagging []string
	for s := range b.subs {
		if s.filter != nil && !s.filter(ev) {
			continue
		}
		select {
		case s.ch <- ev:
		default:
			if s.dropped.Add(1) == 1 || s.dropped.Load()%100 == 0 {
				lagging = append(lagging, s.name)
			}
		}
	}
	b.mu.Unlock()
	for _, name := range lagging {
		b.log.Warn("event subscriber is lagging, events dropped", "subscriber", name, "event", ev.Type)
	}
	return ev
}

// PublishTransient delivers a transient event (core.TransientEventTypes):
// it gets no id and goes only to subscriptions with a filter that accepts
// it, so the recorder (no filter) never persists it and subscribers that
// take everything never see it. It never blocks.
func (b *Bus) PublishTransient(ev core.Event) {
	if ev.Version == 0 {
		ev.Version = core.EventVersion
	}
	if ev.Time.IsZero() {
		ev.Time = b.clock.Now()
	}
	ev.ID = 0
	b.mu.Lock()
	for s := range b.subs {
		if s.filter == nil || !s.filter(ev) {
			continue
		}
		select {
		case s.ch <- ev:
		default:
			// A slow subscriber misses current values: the next sample
			// replaces them, so this is not counted as a drop.
		}
	}
	b.mu.Unlock()
}

// LastID returns the id of the most recently published event.
func (b *Bus) LastID() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.seq
}

// Recorder persists every event to an EventLog in batches.
type Recorder struct {
	bus      *Bus
	store    core.EventLog
	log      *slog.Logger
	sub      *Subscription
	interval time.Duration
}

// NewRecorder subscribes to bus immediately, so that no event published
// after this call is missed, and returns a recorder whose Run persists them.
func NewRecorder(bus *Bus, store core.EventLog, log *slog.Logger) *Recorder {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Recorder{bus: bus, store: store, log: log, sub: bus.Subscribe("recorder", 8192, nil), interval: 200 * time.Millisecond}
}

// Run writes events until ctx is done, then flushes what is buffered.
// A failed write is logged and the batch dropped; the recorder goes on
// (SPEC-0013 A5): while writes keep failing, one line per minute counts
// the lost events. Run may run again after a panic (the subscription is
// closed only when ctx ends).
func (r *Recorder) Run(ctx context.Context) {
	batch := make([]core.Event, 0, 256)
	var lost int
	var lastLog time.Time
	flush := func() {
		if len(batch) == 0 {
			return
		}
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := r.store.AppendEvents(wctx, batch); err != nil {
			lost += len(batch)
			if now := time.Now(); now.Sub(lastLog) >= time.Minute {
				r.log.Error("persist events", "lost", lost, "err", err)
				lost, lastLog = 0, now
			}
		} else if lost > 0 {
			r.log.Error("persist events", "lost", lost)
			lost, lastLog = 0, time.Time{}
		}
		batch = batch[:0]
	}
	timer := time.NewTicker(r.interval)
	defer timer.Stop()
	for {
		select {
		case ev := <-r.sub.C():
			batch = append(batch, ev)
			if len(batch) >= cap(batch) {
				flush()
			}
		case <-timer.C:
			flush()
		case <-ctx.Done():
			for {
				select {
				case ev := <-r.sub.C():
					batch = append(batch, ev)
				default:
					flush()
					r.sub.Close()
					return
				}
			}
		}
	}
}
