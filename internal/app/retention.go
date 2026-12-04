package app

import (
	"context"
	"time"
)

// Retention (SPEC-0012 3.3): every hour, delete the events and audit
// records older than retention.events and retention.audit.
const (
	retentionEvery = time.Hour
	// retentionBatch bounds the rows one DELETE removes, so that the
	// database is never locked for long.
	retentionBatch = 5000
)

// runRetention prunes once at start and then every hour until ctx is
// done.
func (a *App) runRetention(ctx context.Context) {
	a.prune(ctx)
	t := a.Clock.NewTicker(retentionEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
			a.prune(ctx)
		}
	}
}

// prune deletes the expired events and audit records and logs how many.
func (a *App) prune(ctx context.Context) {
	now := a.Clock.Now()
	ev, err := a.State.PruneEvents(ctx, now.Add(-a.Config.Retention.Events.D()), retentionBatch)
	if err != nil && ctx.Err() == nil {
		a.Log.Warn("retention: prune events", "err", err)
	}
	au, err := a.State.PruneAudit(ctx, now.Add(-a.Config.Retention.Audit.D()), retentionBatch)
	if err != nil && ctx.Err() == nil {
		a.Log.Warn("retention: prune audit", "err", err)
	}
	a.Log.Info("retention: pruned expired rows", "events", ev, "audit", au,
		"events_retention", a.Config.Retention.Events.String(), "audit_retention", a.Config.Retention.Audit.String())
}
