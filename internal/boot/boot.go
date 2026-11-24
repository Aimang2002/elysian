// Package boot tracks boot sessions: it recognizes a new boot of the
// machine by the kernel boot id, resets intents to the specs' enabled
// values on a new boot and records when every enabled unit became ready.
package boot

import (
	"context"
	"log/slog"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/events"
	"github.com/Aimang2002/operations/internal/registry"
)

// Unit outcomes in a boot session.
const (
	OutcomePending = "pending"
	OutcomeReady   = "ready"
	OutcomeFailed  = "failed"
)

// Options configures the tracker.
type Options struct {
	Store   core.BootStore
	Intents core.IntentStore
	Bus     *events.Bus
	Clock   core.Clock
	Logger  *slog.Logger
	// SettleTimeout ends a session even if some units never became ready.
	SettleTimeout time.Duration
	// BootID returns the kernel boot id.
	BootID func() (string, error)
	// BootTime returns when the machine booted.
	BootTime func() (time.Time, error)
}

// Tracker detects and records boot sessions.
type Tracker struct {
	opts Options
	log  *slog.Logger
}

// New creates a tracker.
func New(opts Options) *Tracker {
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.SettleTimeout <= 0 {
		opts.SettleTimeout = 5 * time.Minute
	}
	return &Tracker{opts: opts, log: opts.Logger.With("component", "boot")}
}

// Detect returns the current boot session and whether it is new. On a new
// boot the persisted intents are cleared, so every unit starts from its
// spec's enabled value; on a manager restart within the same boot nothing
// is reset. Call it before the unit table is built.
func (t *Tracker) Detect(ctx context.Context) (core.BootSession, bool, error) {
	id, err := t.opts.BootID()
	if err != nil {
		return core.BootSession{}, false, err
	}
	existing, err := t.opts.Store.GetBoot(ctx, id)
	if err == nil {
		return *existing, false, nil
	}
	if !core.IsCode(err, core.CodeNotFound) {
		return core.BootSession{}, false, err
	}
	now := t.opts.Clock.Now()
	started := now
	if t.opts.BootTime != nil {
		if bt, err := t.opts.BootTime(); err == nil {
			started = bt
		}
	}
	b := core.BootSession{ID: id, StartedAt: started, DetectedAt: now}
	if err := t.opts.Intents.ClearIntents(ctx); err != nil {
		return core.BootSession{}, false, err
	}
	if err := t.opts.Store.SaveBoot(ctx, b); err != nil {
		return core.BootSession{}, false, err
	}
	t.opts.Bus.Publish(core.Event{Type: core.EventBootStarted, Data: map[string]any{"boot_id": id, "started_at": started}})
	t.log.Info("new boot session", "boot_id", id, "booted_at", started)
	return b, true, nil
}

// Run records readiness of the units that were enabled when the session
// was detected, until all are ready or the settle timeout passes. It
// returns immediately for a session that is already settled.
func (t *Tracker) Run(ctx context.Context, session core.BootSession, units *registry.Units) {
	if !session.SettledAt.IsZero() {
		return
	}
	sub := t.opts.Bus.Subscribe("boot", 1024, events.TypeFilter(core.EventUnitSyncChanged, core.EventUnitPhaseChanged, core.EventUnitSpecChanged))
	defer sub.Close()

	known := map[core.UnitID]string{}
	for _, u := range session.Units {
		known[u.Unit] = u.Outcome
	}
	pending := map[core.UnitID]bool{}
	for _, v := range units.List() {
		out, seen := known[v.ID]
		if seen && out != OutcomePending {
			continue
		}
		if !seen && !v.Unit.Spec.Enabled {
			continue
		}
		pending[v.ID] = true
		if !seen {
			t.save(ctx, session.ID, core.BootUnit{Unit: v.ID, Outcome: OutcomePending})
		}
	}
	check := func(id core.UnitID) {
		if !pending[id] {
			return
		}
		v, ok := units.Get(id)
		if !ok {
			delete(pending, id)
			return
		}
		if v.Status.Sync == core.SyncOK && v.Status.Intent == core.IntentRunning {
			delete(pending, id)
			t.save(ctx, session.ID, core.BootUnit{Unit: id, ReadyAt: t.opts.Clock.Now(), Outcome: OutcomeReady})
		}
	}
	for id := range pending {
		check(id)
	}
	remaining := t.opts.SettleTimeout - t.opts.Clock.Now().Sub(session.DetectedAt)
	if remaining < 0 {
		remaining = 0
	}
	timeout := time.NewTimer(remaining)
	defer timeout.Stop()
	for len(pending) > 0 {
		select {
		case <-ctx.Done():
			return
		case ev := <-sub.C():
			check(ev.Unit)
		case <-timeout.C:
			for id := range pending {
				t.save(ctx, session.ID, core.BootUnit{Unit: id, Outcome: OutcomeFailed})
			}
			pending = nil
		}
	}
	session.SettledAt = t.opts.Clock.Now()
	if err := t.opts.Store.SaveBoot(ctx, session); err != nil {
		t.log.Error("save boot session", "err", err)
		return
	}
	final, err := t.opts.Store.GetBoot(ctx, session.ID)
	ready, failed := 0, 0
	if err == nil {
		for _, u := range final.Units {
			switch u.Outcome {
			case OutcomeReady:
				ready++
			case OutcomeFailed:
				failed++
			}
		}
	}
	t.opts.Bus.Publish(core.Event{Type: core.EventBootSettled, Data: map[string]any{
		"boot_id": session.ID, "ready": ready, "failed": failed, "duration_seconds": session.SettledAt.Sub(session.StartedAt).Seconds(),
	}})
	t.log.Info("boot session settled", "boot_id", session.ID, "ready", ready, "failed", failed)
}

func (t *Tracker) save(ctx context.Context, bootID string, u core.BootUnit) {
	if err := t.opts.Store.SaveBootUnit(ctx, bootID, u); err != nil {
		t.log.Error("save boot unit", "unit", u.Unit, "err", err)
	}
}
