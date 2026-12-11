package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// TestPruneEventsAndAudit (SPEC-0012 3.3): expired events and audit
// records are deleted in batches, unexpired ones stay; the newest event
// stays even when it is expired.
func TestPruneEventsAndAudit(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	now := time.Now()
	cut := now.Add(-90 * 24 * time.Hour)
	var evs []core.Event
	for i := 1; i <= 23; i++ {
		at := cut.Add(-time.Duration(24-i) * time.Hour) // 1..23: expired
		if i > 13 {
			at = cut.Add(time.Duration(i) * time.Minute) // 14..23: kept
		}
		evs = append(evs, core.Event{ID: uint64(i), Type: core.EventUnitPhaseChanged, Version: 1, Time: at, Unit: unitA})
	}
	if err := s.AppendEvents(ctx, evs); err != nil {
		t.Fatal(err)
	}
	p := core.Principal{Kind: core.PrincipalUser, ID: "-", Name: "x"}
	for i := 0; i < 12; i++ {
		at := cut.Add(-time.Duration(i+1) * time.Minute) // 12 expired
		if i >= 7 {
			at = cut.Add(time.Duration(i) * time.Second) // 5 of them kept
		}
		if err := s.AppendAudit(ctx, core.AuditEntry{Time: at, Principal: p, Action: "auth.login", Result: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.PruneEvents(ctx, cut, 5)
	if err != nil || n != 13 {
		t.Fatalf("pruned %d events, %v", n, err)
	}
	left, _ := s.ListEvents(ctx, core.EventQuery{})
	if len(left) != 10 || left[0].ID != 14 || left[9].ID != 23 {
		t.Fatalf("events left %d (first %d)", len(left), left[0].ID)
	}
	n, err = s.PruneAudit(ctx, cut, 3)
	if err != nil || n != 7 {
		t.Fatalf("pruned %d audit records, %v", n, err)
	}
	if c, _ := s.CountAudit(ctx, core.AuditQuery{}); c != 5 {
		t.Fatalf("audit left %d", c)
	}
	for _, a := range mustAudit(t, s) {
		if a.Time.Before(cut) {
			t.Fatalf("expired audit record kept: %v", a.Time)
		}
	}
	// Nothing more to do.
	if n, _ := s.PruneEvents(ctx, cut, 5); n != 0 {
		t.Fatalf("second prune %d", n)
	}
	// Everything expired: the newest event stays, so ids continue.
	n, err = s.PruneEvents(ctx, now.Add(time.Hour), 4)
	if err != nil || n != 9 {
		t.Fatalf("prune all: %d %v", n, err)
	}
	if last, _ := s.LastEventID(ctx); last != 23 {
		t.Fatalf("last event id %d", last)
	}
	// An empty table is fine.
	s2, _ := open(t)
	if n, err := s2.PruneEvents(ctx, now, 5); err != nil || n != 0 {
		t.Fatalf("empty: %d %v", n, err)
	}
	if _, err := s.PruneAudit(ctx, now, 0); err == nil {
		t.Fatal("batch 0 accepted")
	}
}

func mustAudit(t *testing.T, s *Store) []core.AuditEntry {
	t.Helper()
	out, err := s.ListAudit(context.Background(), core.AuditQuery{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
