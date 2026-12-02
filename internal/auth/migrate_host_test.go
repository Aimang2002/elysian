package auth

import (
	"context"
	"slices"
	"testing"

	"github.com/Aimang2002/operations/internal/core"
)

// TestMigrateHostRead: grants still equal to their template as it was
// before host:read get it; edited grants, custom ones and revoked tokens
// do not; a second run changes nothing.
func TestMigrateHostRead(t *testing.T) {
	ctx := context.Background()
	s, clk := newService(t)
	old := func(tmpl string) []core.Statement {
		p, _ := core.TemplatePermissions(tmpl)
		return []core.Statement{{Permissions: templateBefore(p, core.PermHostRead), Resources: core.Resources{All: true}, Effect: core.EffectAllow}}
	}
	mk := func(id, tmpl string, stmts []core.Statement, revoked bool) {
		tok := core.Token{ID: id, Name: id, Kind: core.TokenKindToken, SecretHash: "h-" + id, Scopes: []core.Scope{},
			Statements: stmts, Template: tmpl, Format: core.TokenFormatPAT, CreatedAt: clk.now, ExpiresAt: clk.now.Add(48 * 3600e9)}
		if revoked {
			tok.RevokedAt = clk.now
		}
		if err := s.opts.Store.CreateToken(ctx, tok); err != nil {
			t.Fatal(err)
		}
	}
	mk("t-read", core.TemplateRead, old(core.TemplateRead), false)
	mk("t-operate", core.TemplateOperate, old(core.TemplateOperate), false)
	mk("t-admin", core.TemplateAdmin, old(core.TemplateAdmin), false)
	mk("t-revoked", core.TemplateRead, old(core.TemplateRead), true)
	edited := old(core.TemplateRead)
	edited[0].Permissions = edited[0].Permissions[:2]
	mk("t-edited", core.TemplateRead, edited, false)
	mk("t-custom", core.TemplateCustom, old(core.TemplateRead), false)
	// An agent from the AI 观察员 template as it was before.
	obs := core.AgentTemplateStatements(core.TemplateAIObserver)
	obs[0].Permissions = templateBefore(obs[0].Permissions, core.PermHostRead)
	if err := s.opts.Store.CreateAgent(ctx, core.Agent{ID: "a1", Name: "observer", Template: core.TemplateAIObserver, Statements: obs, CreatedAt: clk.now}); err != nil {
		t.Fatal(err)
	}
	done, err := s.MigrateHostRead(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range done {
		names = append(names, d.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"observer", "t-admin", "t-operate", "t-read"}) {
		t.Fatalf("migrated %v", names)
	}
	for _, id := range []string{"t-read", "t-operate", "t-admin"} {
		tok, _ := s.opts.Store.GetToken(ctx, id)
		want, _ := core.TemplatePermissions(tok.Template)
		if !sameSet(tok.Statements[0].Permissions, want) {
			t.Errorf("%s: %v, want the template %v", id, tok.Statements[0].Permissions, want)
		}
	}
	for _, id := range []string{"t-revoked", "t-edited", "t-custom"} {
		tok, _ := s.opts.Store.GetToken(ctx, id)
		if slices.Contains(tok.Statements[0].Permissions, core.PermHostRead) {
			t.Errorf("%s was widened", id)
		}
	}
	a, _ := s.opts.Store.GetAgent(ctx, "a1")
	if !slices.Contains(a.Statements[0].Permissions, core.PermHostRead) {
		t.Fatalf("agent %+v", a.Statements)
	}
	if again, _ := s.MigrateHostRead(ctx); len(again) != 0 {
		t.Fatalf("migrated twice: %+v", again)
	}
}
