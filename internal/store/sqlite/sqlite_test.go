package sqlite

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "data", "ops.db")
	s, err := Open(context.Background(), path, core.SystemClock{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

var unitA = core.UnitID{Node: "local", Provider: "process", Name: "a"}
var unitB = core.UnitID{Node: "local", Provider: "process", Name: "b"}

func TestMigrateFreshAndReopen(t *testing.T) {
	ctx := context.Background()
	s, path := open(t)
	v, err := s.SchemaVersion(ctx)
	if err != nil || v != LatestSchemaVersion() {
		t.Fatalf("version %d, %v", v, err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("db mode %v, %v", fi.Mode(), err)
	}
	for _, table := range []string{"events", "jobs", "audit", "sessions", "tokens", "users", "boots", "boot_units", "unit_intents", "idempotency_keys"} {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n); err != nil || n != 1 {
			t.Errorf("table %s missing (%v)", table, err)
		}
	}
	_ = s.Close()
	s2, err := Open(ctx, path, core.SystemClock{})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	if v, _ := s2.SchemaVersion(ctx); v != LatestSchemaVersion() {
		t.Fatalf("version after reopen %d", v)
	}
}

func TestRefuseNewerSchema(t *testing.T) {
	ctx := context.Background()
	s, path := open(t)
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", LatestSchemaVersion()+1)); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if _, err := Open(ctx, path, core.SystemClock{}); err == nil {
		t.Fatal("opened a database with a newer schema")
	}
}

func TestEvents(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	now := time.Now()
	evs := []core.Event{
		{ID: 1, Type: core.EventUnitPhaseChanged, Version: 1, Time: now, Unit: unitA, Data: map[string]any{"phase": "running"}},
		{ID: 2, Type: core.EventJobStarted, Version: 1, Time: now, JobID: "j1", Actor: "user:admin"},
		{ID: 3, Type: core.EventUnitPhaseChanged, Version: 1, Time: now, Unit: unitB},
	}
	if err := s.AppendEvents(ctx, evs); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendEvents(ctx, evs[:1]); err != nil {
		t.Fatalf("duplicate append must be ignored: %v", err)
	}
	last, err := s.LastEventID(ctx)
	if err != nil || last != 3 {
		t.Fatalf("last %d %v", last, err)
	}
	got, err := s.ListEvents(ctx, core.EventQuery{Unit: unitA})
	if err != nil || len(got) != 1 || got[0].Data["phase"] != "running" || got[0].Unit != unitA {
		t.Fatalf("by unit: %+v %v", got, err)
	}
	got, _ = s.ListEvents(ctx, core.EventQuery{AfterID: 1, Types: []core.EventType{core.EventUnitPhaseChanged}})
	if len(got) != 1 || got[0].ID != 3 {
		t.Fatalf("after/type: %+v", got)
	}
}

func TestJobsAndIdempotency(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	j := &core.Job{ID: "j1", Action: core.ActionStart, Targets: []core.UnitID{unitA}, Principal: core.SystemPrincipal("test"),
		State: core.JobQueued, CreatedAt: time.Now(), Reason: "r"}
	if err := s.SaveJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	j.State = core.JobSucceeded
	j.FinishedAt = time.Now()
	if err := s.SaveJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetJob(ctx, "j1")
	if err != nil || got.State != core.JobSucceeded || got.Targets[0] != unitA {
		t.Fatalf("get: %+v %v", got, err)
	}
	if _, err := s.GetJob(ctx, "nope"); !core.IsCode(err, core.CodeNotFound) {
		t.Fatalf("missing job: %v", err)
	}
	list, _ := s.ListJobs(ctx, core.JobQuery{Unit: unitA})
	if len(list) != 1 {
		t.Fatalf("list by unit: %d", len(list))
	}
	list, _ = s.ListJobs(ctx, core.JobQuery{Unit: unitB})
	if len(list) != 0 {
		t.Fatalf("list by other unit: %d", len(list))
	}

	// Concurrent reservations of one key: exactly one wins.
	var created atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec := core.IdempotencyRecord{PrincipalID: "user:admin", Key: "k1", RequestHash: "h", JobID: fmt.Sprintf("job-%d", i), ExpiresAt: time.Now().Add(time.Hour)}
			_, ok, err := s.ReserveIdempotencyKey(ctx, rec)
			if err != nil {
				t.Error(err)
			}
			if ok {
				created.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if created.Load() != 1 {
		t.Fatalf("created %d reservations, want 1", created.Load())
	}
	// Expired records are replaced.
	_, ok, _ := s.ReserveIdempotencyKey(ctx, core.IdempotencyRecord{PrincipalID: "p", Key: "old", RequestHash: "h", JobID: "x", ExpiresAt: time.Now().Add(-time.Second)})
	if !ok {
		t.Fatal("first reservation failed")
	}
	_, ok, _ = s.ReserveIdempotencyKey(ctx, core.IdempotencyRecord{PrincipalID: "p", Key: "old", RequestHash: "h2", JobID: "y", ExpiresAt: time.Now().Add(time.Hour)})
	if !ok {
		t.Fatal("expired reservation was not replaced")
	}
	if err := s.ReleaseIdempotencyKey(ctx, "p", "old"); err != nil {
		t.Fatal(err)
	}
	_, ok, _ = s.ReserveIdempotencyKey(ctx, core.IdempotencyRecord{PrincipalID: "p", Key: "old", RequestHash: "h3", JobID: "z", ExpiresAt: time.Now().Add(time.Hour)})
	if !ok {
		t.Fatal("released key could not be reserved")
	}
}

func TestAuditBootsIntents(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	p := core.Principal{Kind: core.PrincipalUser, ID: "u1", Name: "admin"}
	if err := s.AppendAudit(ctx, core.AuditEntry{Principal: p, Action: string(core.ActionStop), Targets: []core.UnitID{unitA}, Reason: "maintenance", Decision: core.EffectAllow, Result: "succeeded", JobID: "j1"}); err != nil {
		t.Fatal(err)
	}
	_ = s.AppendAudit(ctx, core.AuditEntry{Principal: core.SystemPrincipal("reconciler"), Action: string(core.ActionStart), Targets: []core.UnitID{unitB}, Result: "succeeded"})
	got, err := s.ListAudit(ctx, core.AuditQuery{PrincipalID: "u1"})
	if err != nil || len(got) != 1 || got[0].Reason != "maintenance" || got[0].Principal.Name != "admin" {
		t.Fatalf("audit by principal: %+v %v", got, err)
	}
	got, _ = s.ListAudit(ctx, core.AuditQuery{Unit: unitB})
	if len(got) != 1 || got[0].Principal.Kind != core.PrincipalSystem {
		t.Fatalf("audit by unit: %+v", got)
	}

	if b, err := s.LatestBoot(ctx); err != nil || b != nil {
		t.Fatalf("latest boot on empty db: %+v %v", b, err)
	}
	now := time.Now()
	_ = s.SaveBoot(ctx, core.BootSession{ID: "b1", StartedAt: now.Add(-time.Hour), DetectedAt: now.Add(-time.Hour)})
	_ = s.SaveBoot(ctx, core.BootSession{ID: "b2", StartedAt: now, DetectedAt: now})
	_ = s.SaveBootUnit(ctx, "b2", core.BootUnit{Unit: unitA, ReadyAt: now, Outcome: "ready"})
	b, err := s.LatestBoot(ctx)
	if err != nil || b.ID != "b2" || len(b.Units) != 1 || b.Units[0].Outcome != "ready" {
		t.Fatalf("latest boot: %+v %v", b, err)
	}
	b.SettledAt = now
	_ = s.SaveBoot(ctx, *b)
	b2, _ := s.GetBoot(ctx, "b2")
	if b2.SettledAt.IsZero() {
		t.Fatal("settled_at not saved")
	}
	if list, _ := s.ListBoots(ctx, 10); len(list) != 2 {
		t.Fatalf("boots %d", len(list))
	}

	_ = s.SaveIntent(ctx, unitA, core.IntentStopped)
	_ = s.SaveIntent(ctx, unitA, core.IntentRunning)
	_ = s.SaveIntent(ctx, unitB, core.IntentStopped)
	in, _ := s.LoadIntents(ctx)
	if in[unitA] != core.IntentRunning || in[unitB] != core.IntentStopped {
		t.Fatalf("intents %v", in)
	}
	_ = s.DeleteIntent(ctx, unitB)
	if in, _ = s.LoadIntents(ctx); len(in) != 1 {
		t.Fatalf("after delete %v", in)
	}
	_ = s.ClearIntents(ctx)
	if in, _ = s.LoadIntents(ctx); len(in) != 0 {
		t.Fatalf("after clear %v", in)
	}
}

func TestConcurrentReadWrite(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	var wg sync.WaitGroup
	var next atomic.Uint64
	for w := 0; w < 4; w++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				id := next.Add(1)
				if err := s.AppendEvents(ctx, []core.Event{{ID: id, Type: core.EventUnitSyncChanged, Version: 1, Time: time.Now(), Unit: unitA}}); err != nil {
					t.Error(err)
					return
				}
				if err := s.SaveJob(ctx, &core.Job{ID: fmt.Sprintf("j%d", id), Action: core.ActionStart, Targets: []core.UnitID{unitA}, Principal: core.SystemPrincipal("t"), State: core.JobQueued, CreatedAt: time.Now()}); err != nil {
					t.Error(err)
					return
				}
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				if _, err := s.ListEvents(ctx, core.EventQuery{Unit: unitA, Limit: 10}); err != nil {
					t.Error(err)
					return
				}
				if _, err := s.ListJobs(ctx, core.JobQuery{Unit: unitA, Limit: 10}); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if last, _ := s.LastEventID(ctx); last != 200 {
		t.Fatalf("last id %d, want 200", last)
	}
}

func TestIgnoreList(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	for _, o := range []core.IgnoredObject{
		{Provider: "docker", Name: "Napcat-Backup", IgnoredAt: at, Actor: "user:admin"},
		{Provider: "docker", Name: "redis", IgnoredAt: at},
	} {
		if err := s.Ignore(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	// Ignoring again refreshes the entry; names keep their case.
	if err := s.Ignore(ctx, core.IgnoredObject{Provider: "docker", Name: "redis", IgnoredAt: at.Add(time.Hour), Actor: "token:t1"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListIgnored(ctx)
	if err != nil || len(got) != 2 || got[0].Name != "Napcat-Backup" || got[0].Actor != "user:admin" ||
		!got[1].IgnoredAt.Equal(at.Add(time.Hour)) || got[1].Actor != "token:t1" {
		t.Fatalf("ignored %+v %v", got, err)
	}
	if err := s.Unignore(ctx, "docker", "redis"); err != nil {
		t.Fatal(err)
	}
	if err := s.Unignore(ctx, "docker", "redis"); err != nil {
		t.Fatal("removing a missing entry failed:", err)
	}
	if got, _ := s.ListIgnored(ctx); len(got) != 1 || got[0].Name != "Napcat-Backup" {
		t.Fatalf("after unignore %+v", got)
	}
}
