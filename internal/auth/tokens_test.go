package auth

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

func TestPATFormat(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		s, err := NewPAT()
		if err != nil || !strings.HasPrefix(s, PATPrefix) || len(s) != len(PATPrefix)+36 || !ValidPAT(s) || seen[s] {
			t.Fatalf("%q %v", s, err)
		}
		seen[s] = true
		// Any single-character change breaks the checksum.
		b := []byte(s)
		if b[len(b)-10] == 'a' {
			b[len(b)-10] = 'b'
		} else {
			b[len(b)-10] = 'a'
		}
		if ValidPAT(string(b)) {
			t.Fatalf("tampered %q accepted", b)
		}
	}
	for _, bad := range []string{"", "ops_pat_", "ops_pat_short", "opst_x", PATPrefix + strings.Repeat("!", 36)} {
		if ValidPAT(bad) {
			t.Errorf("%q valid", bad)
		}
	}
}

var adminUser = core.Principal{Kind: core.PrincipalUser, ID: "u1", Role: core.RoleAdmin}

func TestTokenRules(t *testing.T) {
	ctx := context.Background()
	s, clk := newService(t)
	// Default 30 days, at most a year.
	tok, _, err := s.CreateToken(ctx, TokenRequest{Name: "a", Template: core.TemplateRead, Creator: adminUser})
	if err != nil || !tok.ExpiresAt.Equal(clk.now.Add(DefaultTokenTTL)) || tok.Template != core.TemplateRead || tok.Format != core.TokenFormatPAT {
		t.Fatalf("%+v %v", tok, err)
	}
	if _, _, err := s.CreateToken(ctx, TokenRequest{Name: "b", Template: core.TemplateRead, ExpiresIn: MaxTokenTTL + time.Hour, Creator: adminUser}); !core.IsCode(err, core.CodeInvalidArgument) {
		t.Fatalf("over a year: %v", err)
	}
	// Never: only when allowed (admin session + confirmation, checked by the API).
	if _, _, err := s.CreateToken(ctx, TokenRequest{Name: "c", Template: core.TemplateRead, NeverExpires: true, Creator: adminUser}); !core.IsCode(err, core.CodeForbidden) {
		t.Fatalf("never without permission: %v", err)
	}
	tok, _, err = s.CreateToken(ctx, TokenRequest{Name: "c", Template: core.TemplateRead, NeverExpires: true, AllowNever: true, Creator: adminUser})
	if err != nil || !tok.ExpiresAt.IsZero() {
		t.Fatalf("never: %+v %v", tok, err)
	}
	// Tokens cannot create tokens; users cannot exceed themselves.
	tokP := core.Principal{Kind: core.PrincipalToken, ID: "t", Statements: core.TemplateStatements(core.TemplateAdmin)}
	if _, _, err := s.CreateToken(ctx, TokenRequest{Name: "d", Template: core.TemplateRead, Creator: tokP}); !core.IsCode(err, core.CodeForbidden) {
		t.Fatalf("token creating a token: %v", err)
	}
	op := core.Principal{Kind: core.PrincipalUser, ID: "u2", Role: core.RoleOperator}
	if _, _, err := s.CreateToken(ctx, TokenRequest{Name: "e", Template: core.TemplateAdmin, Creator: op}); !core.IsCode(err, core.CodeForbidden) {
		t.Fatalf("operator granting admin: %v", err)
	}
	if _, _, err := s.CreateToken(ctx, TokenRequest{Name: "e", Template: core.TemplateOperate, Creator: op}); err != nil {
		t.Fatalf("operator granting operate: %v", err)
	}
	// Statements: vocabulary, forbidden zone, malformed conditions.
	bad := []core.Statement{
		{Permissions: []core.Permission{"units:fly"}, Resources: core.Resources{All: true}, Effect: core.EffectAllow},
		{Permissions: []core.Permission{core.PermTokensManage}, Resources: core.Resources{All: true}, Effect: core.EffectAllow},
		{Permissions: []core.Permission{core.PermUnitsStop}, Resources: core.Resources{All: true}, Effect: core.EffectDeny, Conditions: &core.Conditions{MaxPerHour: 2}},
		{Permissions: []core.Permission{core.PermUnitsStop}, Resources: core.Resources{All: true}, Effect: core.EffectAllow, Conditions: &core.Conditions{TimeWindow: &core.TimeWindow{From: "25:00", To: "08:00"}}},
		{Permissions: []core.Permission{core.PermUnitsStop}, Resources: core.Resources{All: true, Providers: []string{"docker"}}, Effect: core.EffectAllow},
		{Permissions: []core.Permission{core.PermUnitsStop}, Resources: core.Resources{Units: []string{"nope"}}, Effect: core.EffectAllow},
	}
	for i, st := range bad {
		_, _, err := s.CreateToken(ctx, TokenRequest{Name: "f", Statements: []core.Statement{st}, Creator: adminUser})
		if !core.IsCode(err, core.CodeInvalidArgument) {
			t.Errorf("bad statement %d accepted: %v", i, err)
		}
		if i == 2 || i == 3 {
			if err == nil || !strings.Contains(err.Error(), map[int]string{2: "deny statement takes no conditions", 3: "time_window"}[i]) {
				t.Errorf("statement %d: want the conditions message, got %v", i, err)
			}
		}
	}
	// M5: require_approval and conditions are accepted (SPEC-0007 3.1),
	// and a token cannot be given a require_approval statement on a
	// permission its creator lacks.
	m5 := []core.Statement{
		{Permissions: []core.Permission{core.PermUnitsStop}, Resources: core.Resources{All: true}, Effect: core.EffectRequireApproval,
			Conditions: &core.Conditions{RequirePlan: true}},
		{Permissions: []core.Permission{core.PermUnitsControl, core.PermAutomationPause}, Resources: core.Resources{All: true}, Effect: core.EffectAllow,
			Conditions: &core.Conditions{MaxPerHour: 10, CooldownPerUnit: core.Duration(10 * time.Minute), SourceIPs: []string{"local", "10.0.0.0/8"},
				TimeWindow: &core.TimeWindow{Days: []string{"mon", "fri"}, From: "23:00", To: "08:00"}, MaxUnitsPerJob: 3}},
	}
	if _, _, err := s.CreateToken(ctx, TokenRequest{Name: "m5", Statements: m5, Creator: adminUser}); err != nil {
		t.Fatalf("M5 statements refused: %v", err)
	}
	edit := []core.Statement{{Permissions: []core.Permission{core.PermUnitsEdit}, Resources: core.Resources{All: true}, Effect: core.EffectRequireApproval}}
	if _, _, err := s.CreateToken(ctx, TokenRequest{Name: "m5", Statements: edit, Creator: op}); !core.IsCode(err, core.CodeForbidden) {
		t.Fatalf("operator granting require_approval units:edit beyond itself: %v", err)
	}
	if _, _, err := s.CreateToken(ctx, TokenRequest{Name: "fz", Creator: adminUser, Statements: []core.Statement{
		{Permissions: []core.Permission{core.PermApprovalsDecide}, Resources: core.Resources{All: true}, Effect: core.EffectRequireApproval}}}); !core.IsCode(err, core.CodeInvalidArgument) {
		t.Fatalf("approvals:decide granted: %v", err)
	}
	// A custom token authenticates with its statements.
	custom := []core.Statement{{Permissions: []core.Permission{core.PermUnitsRead, core.PermUnitsControl}, Resources: core.Resources{Providers: []string{"docker"}}, Effect: core.EffectAllow}}
	tok, secret, err := s.CreateToken(ctx, TokenRequest{Name: "g", Statements: custom, Creator: adminUser})
	if err != nil || tok.Template != core.TemplateCustom {
		t.Fatalf("custom %+v %v", tok, err)
	}
	p, err := s.AuthenticateToken(ctx, secret, "198.51.100.7")
	if err != nil || len(p.Statements) != 1 || p.Template != core.TemplateCustom {
		t.Fatalf("principal %+v %v", p, err)
	}
	if got, _ := s.opts.Store.GetToken(ctx, tok.ID); got.LastUsedIP != "198.51.100.7" {
		t.Fatalf("last ip %q", got.LastUsedIP)
	}
}

// TestLegacyTokensAndMigration: pre-M3 tokens (opst_, scopes) keep
// working; the migration gives them their template's statements, keeps
// their expiry and does it once.
func TestLegacyTokensAndMigration(t *testing.T) {
	ctx := context.Background()
	s, clk := newService(t)
	exp := clk.now.Add(48 * time.Hour)
	secrets := map[core.Scope]string{}
	for i, sc := range []core.Scope{core.ScopeRead, core.ScopeOperate, core.ScopeAdmin} {
		secret := TokenPrefix + strings.Repeat(string(rune('a'+i)), 43)
		secrets[sc] = secret
		tok := core.Token{ID: "old-" + string(sc), Name: string(sc), Kind: core.TokenKindToken, SecretHash: HashSecret(secret),
			Scopes: []core.Scope{sc}, CreatedAt: clk.now}
		if sc != core.ScopeAdmin {
			tok.ExpiresAt = exp
		}
		if err := s.opts.Store.CreateToken(ctx, tok); err != nil {
			t.Fatal(err)
		}
	}
	// Before the migration: the scope's template.
	p, err := s.AuthenticateToken(ctx, secrets[core.ScopeOperate], "")
	if err != nil || p.Template != core.TemplateOperate || len(p.Statements) != 1 {
		t.Fatalf("%+v %v", p, err)
	}
	done, err := s.MigrateTokens(ctx)
	if err != nil || len(done) != 3 {
		t.Fatalf("%+v %v", done, err)
	}
	for sc, secret := range secrets {
		got, _ := s.opts.Store.GetToken(ctx, "old-"+string(sc))
		if got.Template != core.ScopeTemplate([]core.Scope{sc}) || got.Format != core.TokenFormatLegacy || len(got.Statements) != 1 {
			t.Errorf("%s: %+v", sc, got)
		}
		if (sc == core.ScopeAdmin) != got.ExpiresAt.IsZero() || (sc != core.ScopeAdmin && !got.ExpiresAt.Equal(exp)) {
			t.Errorf("%s: expiry changed to %v", sc, got.ExpiresAt)
		}
		if _, err := s.AuthenticateToken(ctx, secret, ""); err != nil {
			t.Errorf("%s: legacy secret refused: %v", sc, err)
		}
		for _, perm := range got.Statements[0].Permissions {
			if perm.Forbidden() {
				t.Errorf("%s holds %s", sc, perm)
			}
		}
	}
	if again, _ := s.MigrateTokens(ctx); len(again) != 0 {
		t.Fatalf("migrated twice: %+v", again)
	}
}

func TestLocalAdmin(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	if _, err := s.LocalAdmin(ctx); !core.IsCode(err, core.CodeUnauthenticated) {
		t.Fatalf("no admin: %v", err)
	}
	if _, err := s.CreateUser(ctx, "viewer", "a-long-password-1", core.RoleViewer); err != nil {
		t.Fatal(err)
	}
	u, err := s.CreateUser(ctx, "root", "a-long-password-2", core.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.LocalAdmin(ctx)
	if err != nil || p.ID != u.ID || p.Channel != core.ChannelLocal || p.Kind != core.PrincipalUser || p.Role != core.RoleAdmin {
		t.Fatalf("%+v %v", p, err)
	}
}
