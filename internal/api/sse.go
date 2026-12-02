package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/events"
)

type sseWriter struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

// startSSE sends the stream headers. It lifts the server's write timeout
// for this response only.
func startSSE(w http.ResponseWriter) (*sseWriter, error) {
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return nil, err
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	s := &sseWriter{w: w, rc: rc}
	if err := s.flush(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *sseWriter) flush() error {
	if err := s.rc.Flush(); err != nil {
		if errors.Is(err, http.ErrNotSupported) {
			return errNotFlushable
		}
		return err
	}
	return nil
}

func (s *sseWriter) event(id, typ string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	var sb strings.Builder
	if id != "" {
		sb.WriteString("id: " + id + "\n")
	}
	sb.WriteString("event: " + typ + "\n")
	sb.WriteString("data: ")
	sb.Write(b)
	sb.WriteString("\n\n")
	if _, err := io.WriteString(s.w, sb.String()); err != nil {
		return err
	}
	return s.flush()
}

func (s *sseWriter) comment(text string) error {
	if _, err := io.WriteString(s.w, ": "+text+"\n\n"); err != nil {
		return err
	}
	return s.flush()
}

// streamEvents is GET /events/stream. Order of operations: subscribe
// first, then replay persisted events after Last-Event-ID up to the bus
// position at subscription time, then forward live events newer than what
// was replayed. A subscriber that falls behind gets stream.reset and the
// stream ends; the client reconnects with Last-Event-ID.
func (s *Server) streamEvents(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	var unit core.UnitID
	if raw := q.Get("unit"); raw != "" {
		id, err := core.ParseUnitID(raw)
		if err != nil {
			return err
		}
		unit = id
	}
	var types []core.EventType
	for _, t := range splitList(q.Get("type")) {
		types = append(types, core.EventType(t))
	}
	var last uint64
	if raw := r.Header.Get("Last-Event-ID"); raw != "" {
		last, _ = strconv.ParseUint(raw, 10, 64)
	} else if raw := q.Get("last_event_id"); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return core.NewError(core.CodeInvalidArgument, "last_event_id must be an event id")
		}
		last = n
	}
	typeSet := map[core.EventType]bool{}
	for _, t := range types {
		typeSet[t] = true
	}
	see := s.visible(r)
	match := func(e core.Event) bool {
		if e.Type.Transient() {
			// Transient events (host.sample) only when asked for by type.
			return typeSet[e.Type] && unit.IsZero()
		}
		return (unit.IsZero() || e.Unit == unit) && (len(typeSet) == 0 || typeSet[e.Type]) && (e.Unit.IsZero() || see(e.Unit))
	}
	sub := s.d.Bus.Subscribe("sse:"+infoFrom(r.Context()).requestID, 256, events.Filter(match))
	defer sub.Close()
	head := s.d.Bus.LastID()

	out, err := startSSE(w)
	if err != nil {
		return err
	}
	ctx := r.Context()
	sent := last
	if last > 0 && last < head {
		if err := s.replay(ctx, out, unit, types, &sent, head); err != nil {
			return nil
		}
	}
	tick := time.NewTicker(s.heartbeat)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-sub.C():
			if !ok {
				return nil
			}
			if sub.Dropped() > 0 {
				_ = out.event("", "stream.reset", map[string]any{"reason": "client too slow; reconnect with Last-Event-ID"})
				return nil
			}
			if ev.ID == 0 { // transient: no id, so Last-Event-ID is untouched
				if err := out.event("", string(ev.Type), ev); err != nil {
					return nil
				}
				continue
			}
			if ev.ID <= sent {
				continue
			}
			if err := out.event(strconv.FormatUint(ev.ID, 10), string(ev.Type), s.redactEvent(ev)); err != nil {
				return nil
			}
			sent = ev.ID
		case <-tick.C:
			if err := out.comment("ping"); err != nil {
				return nil
			}
		}
	}
}

// replay sends persisted events after *sent up to head. Events are
// persisted asynchronously, so it waits briefly for the store to catch up.
func (s *Server) replay(ctx context.Context, out *sseWriter, unit core.UnitID, types []core.EventType, sent *uint64, head uint64) error {
	deadline := time.Now().Add(2 * time.Second)
	for {
		stored, err := s.d.State.LastEventID(ctx)
		if err != nil {
			return err
		}
		if stored >= head || time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	for {
		batch, err := s.d.State.ListEvents(ctx, core.EventQuery{Unit: unit, Types: types, AfterID: *sent, Limit: 1000})
		if err != nil {
			return err
		}
		for _, e := range batch {
			if e.ID > head {
				return nil
			}
			if err := out.event(strconv.FormatUint(e.ID, 10), string(e.Type), s.redactEvent(e)); err != nil {
				return err
			}
			*sent = e.ID
		}
		if len(batch) < 1000 {
			return nil
		}
	}
}

// redactEvent cleans the strings of an event's details (SPEC-0007 3.4).
func (s *Server) redactEvent(e core.Event) core.Event {
	if e.Data != nil && s.d.Redactor != nil {
		if m, ok := s.d.Redactor.Value(map[string]any(e.Data)).(map[string]any); ok {
			e.Data = m
		}
	}
	return e
}

// unitLogs is GET /units/{id}/logs: JSON lines, or SSE with follow=1.
func (s *Server) unitLogs(w http.ResponseWriter, r *http.Request) error {
	v, err := s.lookupUnit(r)
	if err != nil {
		return err
	}
	p, ok := s.d.Providers.Get(v.Unit.Spec.Provider)
	lg, isLogger := p.(core.Logger)
	if !ok || !isLogger {
		return core.Errorf(core.CodeUnsupported, "unit %s does not provide logs", v.ID)
	}
	tail := 200
	if raw := r.URL.Query().Get("tail"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 10000 {
			return core.NewError(core.CodeInvalidArgument, "tail must be between 0 and 10000")
		}
		tail = n
	}
	follow := boolParam(r, "follow")
	if !follow {
		lines := []core.LogLine{}
		if tail > 0 {
			st, err := lg.Logs(r.Context(), v.Ref(), core.LogQuery{Tail: tail})
			if err != nil {
				return err
			}
			defer st.Close()
			for {
				l, err := st.Next(r.Context())
				if err != nil {
					break
				}
				l.Text = s.d.Redactor.String(l.Text)
				lines = append(lines, l)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"lines": lines})
		return nil
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	st, err := lg.Logs(ctx, v.Ref(), core.LogQuery{Tail: tail, Follow: true})
	if err != nil {
		return err
	}
	defer st.Close()
	out, err := startSSE(w)
	if err != nil {
		return err
	}
	lines := make(chan core.LogLine, 256)
	go func() {
		defer close(lines)
		for {
			l, err := st.Next(ctx)
			if err != nil {
				return
			}
			select {
			case lines <- l:
			case <-ctx.Done():
				return
			}
		}
	}()
	tick := time.NewTicker(s.heartbeat)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case l, ok := <-lines:
			if !ok {
				return nil
			}
			l.Text = s.d.Redactor.String(l.Text)
			name := "line"
			if l.Gap {
				name = "gap" // lines may have been skipped here (unrecoverable rotation)
			}
			if err := out.event("", name, l); err != nil {
				return nil
			}
		case <-tick.C:
			if err := out.comment("ping"); err != nil {
				return nil
			}
		}
	}
}
