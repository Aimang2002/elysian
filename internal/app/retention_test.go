package app

import (
	"context"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/core"
)

// TestRetentionPrunesByConfig (SPEC-0012 3.3): the hourly cleanup uses
// retention.audit and retention.events, deletes what is older and keeps
// what is younger.
func TestRetentionPrunesByConfig(t *testing.T) {
	home := t.TempDir()
	h := startCfg(t, home, "boot-1", time.Second, 30*time.Second, false, func(c *config.Config) {
		c.Retention = config.RetentionConfig{Events: config.Period(7 * 24 * time.Hour), Audit: config.Period(30 * 24 * time.Hour)}
	})
	ctx := context.Background()
	now := time.Now()
	// Event ids grow with time, so the store deletes below the first
	// young event (its own test covers that); here a young event stays.
	last, err := h.app.State.LastEventID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	young := core.Event{ID: last + 1000, Type: core.EventAuthFailed, Version: 1, Time: now.Add(-6 * 24 * time.Hour)}
	if err := h.app.State.AppendEvents(ctx, []core.Event{young}); err != nil {
		t.Fatal(err)
	}
	p := core.Principal{Kind: core.PrincipalUser, ID: "-", Name: "x"}
	for _, age := range []time.Duration{31 * 24 * time.Hour, 29 * 24 * time.Hour} {
		if err := h.app.State.AppendAudit(ctx, core.AuditEntry{Time: now.Add(-age), Principal: p, Action: "test.retention", Result: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	h.app.prune(ctx)
	got, _ := h.app.State.ListEvents(ctx, core.EventQuery{Types: []core.EventType{core.EventAuthFailed}})
	if len(got) != 1 || got[0].ID != last+1000 {
		t.Fatalf("events after pruning: %+v", got)
	}
	audit, _ := h.app.State.ListAudit(ctx, core.AuditQuery{Limit: 100})
	n := 0
	for _, a := range audit {
		if a.Action == "test.retention" {
			n++
			if a.Time.Before(now.Add(-30 * 24 * time.Hour)) {
				t.Fatalf("expired audit kept: %v", a.Time)
			}
		}
	}
	if n != 1 {
		t.Fatalf("audit records left: %d", n)
	}
}
