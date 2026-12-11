package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/events"
	"github.com/Aimang2002/elysian/internal/host"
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
	b, err := json.Marshal(cleanFor(s.w, data))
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
//
// host.sample needs host:read. With host_interval (SPEC-0009) a connection
// gets it at its own interval: below the recording interval from the live
// sampler (which runs while such connections exist), above it every n-th
// recorded sample.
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
	hostIv, err := hostIntervalParam(r)
	if err != nil {
		return err
	}
	wantHost := typeSet[core.EventHostSample] && unit.IsZero()
	if typeSet[core.EventHostSample] && !s.mayReadHost(r) {
		return core.NewError(core.CodeForbidden, "the host.sample event needs the permission host:read").
			WithDetail("permission", string(core.PermHostRead))
	}
	release, err := s.openStream(r)
	if err != nil {
		return err
	}
	defer release()
	var (
		liveC    <-chan host.LiveSample
		liveIv   time.Duration
		recorded time.Duration // the recording interval, when host_interval is slower
	)
	if wantHost && hostIv > 0 && s.d.Host != nil {
		if sub, ok := s.d.Host.SubscribeLive(hostIv); ok {
			defer sub.Close()
			liveC, liveIv = sub.C(), sub.Interval()
		} else if hostIv > s.d.Host.Interval() {
			recorded = s.d.Host.Interval()
		}
	}
	visible := s.eventVisible(r)
	match := func(e core.Event) bool {
		if e.Type.Transient() {
			// Transient events (host.sample) only when asked for by type,
			// and not from the bus when the live sampler serves them.
			return typeSet[e.Type] && unit.IsZero() && liveC == nil
		}
		return (unit.IsZero() || e.Unit == unit) && (len(typeSet) == 0 || typeSet[e.Type]) && visible(e)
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
		if err := s.replay(ctx, out, unit, types, visible, &sent, head); err != nil {
			return nil
		}
	}
	tick := time.NewTicker(s.heartbeat)
	defer tick.Stop()
	var lastHost time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case ls, ok := <-liveC:
			if !ok {
				liveC = nil
				continue
			}
			if err := out.event("", string(core.EventHostSample), liveEvent(ls, liveIv)); err != nil {
				return nil
			}
		case ev, ok := <-sub.C():
			if !ok {
				return nil
			}
			if sub.Dropped() > 0 {
				_ = out.event("", "stream.reset", map[string]any{"reason": "client too slow; reconnect with Last-Event-ID"})
				return nil
			}
			if ev.ID == 0 { // transient: no id, so Last-Event-ID is untouched
				if ev.Type == core.EventHostSample && recorded > 0 {
					// A slower interval: every n-th recorded sample.
					if !lastHost.IsZero() && ev.Time.Sub(lastHost) < hostIv-recorded/2 {
						continue
					}
					lastHost = ev.Time
				}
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

// hostIntervalParam reads host_interval: a duration ("100ms", "1s", "1m"),
// limited to 100 ms–60 s; 0 without it.
func hostIntervalParam(r *http.Request) (time.Duration, error) {
	raw := r.URL.Query().Get("host_interval")
	if raw == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, core.NewError(core.CodeInvalidArgument, "host_interval must be a positive duration such as 100ms, 1s or 1m").
			WithDetail("host_interval", raw)
	}
	return host.ClampInterval(d), nil
}

// mayReadHost reports whether the caller holds host:read.
func (s *Server) mayReadHost(r *http.Request) bool {
	info := infoFrom(r.Context())
	if info.principal.Kind == core.PrincipalSystem {
		return true
	}
	d, err := s.d.Policy.Decide(r.Context(), core.PolicyRequest{Principal: info.principal, Action: "host.get",
		Permission: core.PermHostRead, Risk: core.RiskR0, Source: info.clientIP})
	return err == nil && d.Effect == core.EffectAllow
}

// liveEvent is the host.sample event of a live sample: live is true,
// interval is the connection's, sampled_at gives the time of the values
// that were not read at time (by category).
func liveEvent(ls host.LiveSample, interval time.Duration) core.Event {
	at := make(map[string]any, len(ls.SampledAt))
	for c, t := range ls.SampledAt {
		if !t.IsZero() {
			at[c] = t.UTC().Format(time.RFC3339Nano)
		}
	}
	return core.Event{Type: core.EventHostSample, Version: core.EventVersion, Time: ls.Time,
		Data: map[string]any{"time": ls.Time.UTC().Format(time.RFC3339Nano), "values": ls.Values, "live": true,
			"interval": interval.String(), "sampled_at": at}}
}

// replay sends persisted events after *sent up to head. Events are
// persisted asynchronously, so it waits briefly for the store to catch up.
func (s *Server) replay(ctx context.Context, out *sseWriter, unit core.UnitID, types []core.EventType, visible func(core.Event) bool,
	sent *uint64, head uint64) error {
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
			if !visible(e) {
				*sent = e.ID
				continue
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

// eventVisible returns whether the request's principal may receive an
// event (live or replayed): an event of a unit needs that unit to be in
// its scope. A principal with a limited scope (SPEC-0013 B4) gets no
// event that belongs to no unit (boot, alert, inbox, approval, auth
// events), except the job events of jobs it may see (every target in its
// scope, no inbox objects).
func (s *Server) eventVisible(r *http.Request) func(core.Event) bool {
	see := s.visible(r)
	scoped := s.scoped(r)
	return func(e core.Event) bool {
		switch {
		case !e.Unit.IsZero():
			return see(e.Unit)
		case !scoped:
			return true
		case e.JobID == "" || e.Data["objects"] != nil:
			return false
		}
		targets := eventTargets(e.Data["targets"])
		if len(targets) == 0 {
			return false
		}
		for _, t := range targets {
			if !see(t) {
				return false
			}
		}
		return true
	}
}

// eventTargets reads a job event's targets: unit ids as published, or
// their JSON form when replayed from the store. An unreadable target
// yields nil.
func eventTargets(v any) []core.UnitID {
	switch ts := v.(type) {
	case []core.UnitID:
		return ts
	case []any:
		out := make([]core.UnitID, 0, len(ts))
		for _, x := range ts {
			str, ok := x.(string)
			if !ok {
				return nil
			}
			id, err := core.ParseUnitID(str)
			if err != nil {
				return nil
			}
			out = append(out, id)
		}
		return out
	}
	return nil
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
	release, err := s.openStream(r)
	if err != nil {
		return err
	}
	defer release()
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

// streamSlots bounds the long-lived streams (SPEC-0013 A3): event streams
// (with or without the live host sampler) and log follows, per principal
// and in all. A refused stream gets 429 rate_limited before anything is
// started; a stream's slot is given back when it ends.
type streamSlots struct {
	perPrincipal, total int

	mu    sync.Mutex
	open  map[string]int
	count int
}

func newStreamSlots(perPrincipal, total int) *streamSlots {
	return &streamSlots{perPrincipal: max(1, perPrincipal), total: max(1, total), open: map[string]int{}}
}

// acquire takes a slot for key (the principal) and returns the function
// that gives it back.
func (t *streamSlots) acquire(key string) (func(), error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.open[key] >= t.perPrincipal {
		return nil, core.Errorf(core.CodeRateLimited, "this principal already has %d open streams", t.perPrincipal).
			WithHint("close a stream (an event stream or a log follow) first").
			WithDetail("limit", t.perPrincipal).WithDetail("scope", "principal")
	}
	if t.count >= t.total {
		return nil, core.Errorf(core.CodeRateLimited, "the panel already has %d open streams", t.total).
			WithHint("retry later").WithDetail("limit", t.total).WithDetail("scope", "total")
	}
	t.open[key]++
	t.count++
	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.open[key]--; t.open[key] <= 0 {
				delete(t.open, key)
			}
			t.count--
		})
	}, nil
}

// openStream takes a stream slot for the request's principal.
func (s *Server) openStream(r *http.Request) (func(), error) {
	return s.streams.acquire(infoFrom(r.Context()).principal.String())
}
