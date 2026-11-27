package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

func TestAccounts(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	now := time.Now()
	u := core.User{ID: "u1", Username: "admin", PasswordHash: "h1", Role: core.RoleAdmin, CreatedAt: now, UpdatedAt: now}
	if err := s.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateUser(ctx, u); !core.IsCode(err, core.CodeAlreadyExists) {
		t.Fatalf("duplicate user: %v", err)
	}
	if n, _ := s.CountUsers(ctx); n != 1 {
		t.Fatal(n)
	}
	got, err := s.GetUserByName(ctx, "admin")
	if err != nil || got.PasswordHash != "h1" || got.Role != core.RoleAdmin {
		t.Fatalf("%+v %v", got, err)
	}
	if err := s.UpdateUserPassword(ctx, "u1", "h2"); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.GetUser(ctx, "u1"); got.PasswordHash != "h2" {
		t.Fatal("password not updated")
	}
	if _, err := s.GetUserByName(ctx, "nobody"); !core.IsCode(err, core.CodeNotFound) {
		t.Fatal(err)
	}

	sess := core.Session{IDHash: "sh", UserID: "u1", CSRFHash: "ch", CreatedAt: now, ExpiresAt: now.Add(time.Hour), LastSeenAt: now}
	if err := s.CreateSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	old := core.Session{IDHash: "old", UserID: "u1", CSRFHash: "x", CreatedAt: now, ExpiresAt: now.Add(-time.Hour), LastSeenAt: now}
	_ = s.CreateSession(ctx, old)
	_ = s.DeleteExpiredSessions(ctx, now)
	if _, err := s.GetSession(ctx, "old"); !core.IsCode(err, core.CodeNotFound) {
		t.Fatal("expired session kept")
	}
	gs, err := s.GetSession(ctx, "sh")
	if err != nil || gs.CSRFHash != "ch" {
		t.Fatalf("%+v %v", gs, err)
	}
	_ = s.DeleteUserSessions(ctx, "u1")
	if _, err := s.GetSession(ctx, "sh"); !core.IsCode(err, core.CodeNotFound) {
		t.Fatal("user sessions kept")
	}

	tok := core.Token{ID: "t1", Name: "ci", Kind: core.TokenKindToken, SecretHash: "th", Scopes: []core.Scope{core.ScopeRead}, CreatedAt: now}
	if err := s.CreateToken(ctx, tok); err != nil {
		t.Fatal(err)
	}
	gt, err := s.GetTokenByHash(ctx, "th")
	if err != nil || gt.ID != "t1" || gt.Scopes[0] != core.ScopeRead || !gt.ExpiresAt.IsZero() {
		t.Fatalf("%+v %v", gt, err)
	}
	_ = s.TouchToken(ctx, "t1", now, "203.0.113.9")
	if gt, _ := s.GetToken(ctx, "t1"); gt.LastUsedIP != "203.0.113.9" || gt.Format != core.TokenFormatLegacy || gt.Statements != nil {
		t.Fatalf("touched %+v", gt)
	}
	st := core.TemplateStatements(core.TemplateRead)
	if err := s.SetTokenGrant(ctx, "t1", st, core.TemplateRead); err != nil {
		t.Fatal(err)
	}
	if gt, _ := s.GetToken(ctx, "t1"); gt.Template != core.TemplateRead || len(gt.Statements) != 1 || !gt.Statements[0].Resources.All {
		t.Fatalf("grant %+v", gt)
	}
	pat := core.Token{ID: "t2", Name: "new", Kind: core.TokenKindToken, SecretHash: "th2", Scopes: []core.Scope{}, Statements: st,
		Template: core.TemplateRead, Format: core.TokenFormatPAT, CreatedAt: now}
	if err := s.CreateToken(ctx, pat); err != nil {
		t.Fatal(err)
	}
	if gt, _ := s.GetToken(ctx, "t2"); gt.Format != core.TokenFormatPAT || gt.Template != core.TemplateRead || len(gt.Statements) != 1 {
		t.Fatalf("pat %+v", gt)
	}
	if err := s.SetTokenGrant(ctx, "nope", st, ""); !core.IsCode(err, core.CodeNotFound) {
		t.Fatal(err)
	}
	if err := s.RevokeToken(ctx, "t2", now); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeToken(ctx, "t1", now); err != nil {
		t.Fatal(err)
	}
	list, _ := s.ListTokens(ctx)
	if len(list) != 2 || list[0].RevokedAt.IsZero() || list[0].LastUsedAt.IsZero() {
		t.Fatalf("%+v", list)
	}
	if err := s.RevokeToken(ctx, "nope", now); !core.IsCode(err, core.CodeNotFound) {
		t.Fatal(err)
	}
}

func TestPaging(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	base := time.Now()
	for i := 1; i <= 5; i++ {
		_ = s.AppendEvents(ctx, []core.Event{{ID: uint64(i), Type: core.EventUnitSyncChanged, Version: 1, Time: base, Unit: unitA}})
		_ = s.SaveJob(ctx, &core.Job{ID: string(rune('a' + i)), Action: core.ActionStart, Targets: []core.UnitID{unitA},
			Principal: core.SystemPrincipal("t"), State: core.JobQueued, CreatedAt: base.Add(time.Duration(i) * time.Second)})
		_ = s.AppendAudit(ctx, core.AuditEntry{Principal: core.SystemPrincipal("t"), Action: "x", Result: "ok"})
	}
	evs, _ := s.ListEvents(ctx, core.EventQuery{Desc: true, BeforeID: 4, Limit: 2})
	if len(evs) != 2 || evs[0].ID != 3 || evs[1].ID != 2 {
		t.Fatalf("events %+v", evs)
	}
	jobs, _ := s.ListJobs(ctx, core.JobQuery{Limit: 2})
	if len(jobs) != 2 || jobs[0].ID != "f" {
		t.Fatalf("jobs %v", jobs[0].ID)
	}
	more, _ := s.ListJobs(ctx, core.JobQuery{Limit: 2, BeforeCreated: jobs[1].CreatedAt, BeforeID: jobs[1].ID})
	if len(more) != 2 || more[0].ID != "d" {
		t.Fatalf("jobs page 2 %v", more)
	}
	audit, _ := s.ListAudit(ctx, core.AuditQuery{BeforeID: 3})
	if len(audit) != 2 || audit[0].ID != 2 {
		t.Fatalf("audit %+v", audit)
	}
}
