package docker

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// Watch implements core.Watcher. Each (re)connection subscribes to the
// container event stream first, then observes every known unit once (the
// full resync), then follows the events: an event during the full resync
// is buffered in the stream and handled afterwards, so nothing is missed.
// While the daemon is unreachable every docker unit is unknown with
// docker_unavailable; reconnects back off up to 30s. The watcher stays
// idle until the provider has a unit.
func (p *Provider) Watch(ctx context.Context, sink chan<- core.Observation) error {
	backoff := time.Second
	for {
		if p.count() == 0 {
			select {
			case <-ctx.Done():
				return nil
			case <-p.changed:
				continue
			}
		}
		connected, err := p.watchOnce(ctx, sink)
		if ctx.Err() != nil {
			return nil
		}
		if connected {
			backoff = time.Second
		}
		p.log.Warn("docker event stream lost", "err", err, "retry_in", backoff)
		now := p.opts.Clock.Now()
		for id := range p.snapshot() {
			if !p.send(ctx, sink, unavailable(id, now, err)) {
				return nil
			}
		}
		p.at("disconnected")
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		if backoff *= 2; backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
}

func (p *Provider) at(point string) {
	if p.hook != nil {
		p.hook(point)
	}
}

func (p *Provider) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.units)
}

func (p *Provider) snapshot() map[core.UnitID]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make(map[core.UnitID]string, len(p.units))
	for k, v := range p.units {
		out[k] = v
	}
	return out
}

func (p *Provider) send(ctx context.Context, sink chan<- core.Observation, o core.Observation) bool {
	select {
	case sink <- o:
		return true
	case <-ctx.Done():
		return false
	}
}

// watchOnce runs one connection; connected reports that the stream was
// established (for the backoff).
func (p *Provider) watchOnce(ctx context.Context, sink chan<- core.Observation) (connected bool, err error) {
	if _, err := p.c.version(ctx); err != nil {
		return false, err
	}
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	body, dec, err := p.c.events(sctx)
	if err != nil {
		return false, err
	}
	defer body.Close()
	p.at("subscribed")
	for id, name := range p.snapshot() {
		if !p.send(ctx, sink, p.observe(ctx, id, name)) {
			return true, ctx.Err()
		}
	}
	p.at("resynced")
	for {
		var ev event
		if err := dec.Decode(&ev); err != nil {
			if errors.Is(err, io.EOF) {
				err = &unavailableError{detail: "event stream closed"}
			}
			return true, err
		}
		if ev.Type != "container" {
			continue
		}
		names := map[string]bool{ev.Actor.Attributes["name"]: true}
		if old := strings.TrimPrefix(ev.Actor.Attributes["oldName"], "/"); old != "" {
			names[old] = true
		}
		for id, name := range p.snapshot() {
			if names[name] {
				if !p.send(ctx, sink, p.observe(ctx, id, name)) {
					return true, ctx.Err()
				}
			}
		}
		p.at("event")
	}
}
