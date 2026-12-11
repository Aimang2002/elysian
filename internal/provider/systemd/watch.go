package systemd

import (
	"context"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Aimang2002/elysian/internal/core"
)

// Watch implements core.Watcher with one loop per bus.
//
// Each connection subscribes to PropertiesChanged, UnitNew, UnitRemoved
// and JobRemoved before anything else (the user bus also calls
// Subscribe), then the loop observes every unit of the scope once (the
// full resync), then follows the signals: a property change re-reads the
// unit (the signal's payload is not trusted, so signals out of order do
// no harm). While a bus is down its units are unknown with
// systemd_unavailable, sent once per outage and logged once; redials back
// off from Options.Reconnect up to 30s. The user bus is watched whether or
// not there are user units (discovery needs it); the system bus only while
// there are system units, and its units are also polled because the
// system manager sends signals only to subscribers.
func (p *Provider) Watch(ctx context.Context, sink chan<- core.Observation) error {
	var wg sync.WaitGroup
	core.GoLoop(ctx, &wg, "systemd.watch.user", func(ctx context.Context) { p.watchScope(ctx, ScopeUser, p.user.bus, sink) })
	core.GoLoop(ctx, &wg, "systemd.watch.system", func(ctx context.Context) { p.watchScope(ctx, ScopeSystem, p.system, sink) })
	wg.Wait()
	return nil
}

func (p *Provider) send(ctx context.Context, sink chan<- core.Observation, o core.Observation) bool {
	select {
	case sink <- o:
		return true
	case <-ctx.Done():
		return false
	}
}

func (p *Provider) notifyDiscovery() { signal(p.discover) }

// resync observes every unit of a scope.
func (p *Provider) resync(ctx context.Context, scope string, sink chan<- core.Observation) bool {
	for id, t := range p.snapshot(scope) {
		if !p.send(ctx, sink, p.observe(ctx, id, t.ref)) {
			return false
		}
	}
	return true
}

func (p *Provider) watchScope(ctx context.Context, scope string, b *bus, sink chan<- core.Observation) {
	backoff := p.opts.Reconnect
	up := false     // the last state we acted on
	logged := false // the current outage was logged
	var retry <-chan time.Time
	var poll *time.Ticker
	var pollC <-chan time.Time
	if scope == ScopeSystem {
		poll = time.NewTicker(p.opts.SystemPoll)
		defer poll.Stop()
		pollC = poll.C
	}
	wanted := func() bool { return scope == ScopeUser || len(p.snapshot(scope)) > 0 }
	dial := func() {
		retry = nil
		if !wanted() {
			return
		}
		if _, err := b.get(ctx, true); err != nil && ctx.Err() == nil {
			retry = time.After(backoff)
			if backoff *= 2; backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
	// onState reacts to the bus coming up or going down.
	onState := func() bool {
		now := b.connected()
		switch {
		case now && !up:
			up, backoff, retry = true, p.opts.Reconnect, nil
			if logged {
				p.log.Info("systemd bus reconnected", "scope", scope)
			}
			logged = false
			if scope == ScopeUser {
				p.notifyDiscovery()
			}
			p.at(scope + ":connected")
			if !p.resync(ctx, scope, sink) {
				return false
			}
			p.at(scope + ":resynced")
		case !now && (up || !logged):
			err := b.lastError()
			if wanted() {
				if !logged {
					p.log.Warn("systemd bus unavailable", "scope", scope, "err", err, "retry_in", backoff)
				}
				logged = true
				t := p.opts.Clock.Now()
				for id, tr := range p.snapshot(scope) {
					if !p.send(ctx, sink, unavailableObs(id, tr.ref, t, err)) {
						return false
					}
				}
			}
			if up && scope == ScopeUser {
				p.notifyDiscovery()
			}
			up = false
			p.at(scope + ":disconnected")
			if retry == nil {
				dial()
				if b.connected() {
					return true // the next state signal handles it
				}
			}
		}
		return true
	}
	dial()
	if !onState() {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-b.state:
			if !onState() {
				return
			}
		case <-retry:
			dial()
			if !onState() {
				return
			}
		case <-p.changed[scope]:
			// A unit was added: the system bus may be needed now.
			if !up && retry == nil && wanted() {
				dial()
				if !onState() {
					return
				}
			}
		case <-b.events:
			if !p.handleChanges(ctx, scope, b, sink) {
				return
			}
		case <-pollC:
			if up && !p.resync(ctx, scope, sink) {
				return
			}
		}
	}
}

// handleChanges re-observes the units the signals named.
func (p *Provider) handleChanges(ctx context.Context, scope string, b *bus, sink chan<- core.Observation) bool {
	dirty, names := b.takeChanges()
	external := false
	for name := range names {
		if !p.selfLoaded(scope, name) {
			external = true
		}
	}
	// Only units in the inbox (discovered and not managed) change it.
	p.mu.Lock()
	managed := map[string]bool{}
	for _, t := range p.units {
		if t.ref.Scope == scope {
			managed[t.ref.Unit] = true
		}
	}
	inbox := false
	for path := range dirty {
		if name, ok := p.discovered[path]; ok && !managed[name] && !p.selfLoadedLocked(scope, name) {
			inbox = true
		}
	}
	p.mu.Unlock()
	if scope == ScopeUser && (external || inbox) {
		p.notifyDiscovery()
	}
	for id, t := range p.snapshot(scope) {
		appeared := names[t.ref.Unit] && !p.selfLoaded(scope, t.ref.Unit)
		changed := t.path != "" && dirty[t.path]
		switch {
		case appeared:
			// Appearing or disappearing, not caused by our own loading
			// (or systemd unloading the unit again afterwards).
			if !p.send(ctx, sink, p.observe(ctx, id, t.ref)) {
				return false
			}
		case changed && p.selfLoaded(scope, t.ref.Unit):
			// Most likely the change our own LoadUnit announced: read it
			// without loading, so that systemd unloading the unit again
			// cannot start a load/unload cycle.
			if o, ok := p.observeLoaded(ctx, id, t.ref); ok && !p.send(ctx, sink, o) {
				return false
			}
		case changed:
			if !p.send(ctx, sink, p.observe(ctx, id, t.ref)) {
				return false
			}
		}
	}
	p.at(scope + ":event")
	return true
}

// markDiscovered remembers the object paths of the last discovery.
func (p *Provider) markDiscovered(paths map[dbus.ObjectPath]string) {
	m := make(map[dbus.ObjectPath]string, len(paths))
	for k, v := range paths {
		m[k] = v
	}
	p.mu.Lock()
	p.discovered = m
	p.mu.Unlock()
}
