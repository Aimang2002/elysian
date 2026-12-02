package auth

import (
	"context"
	"slices"

	"github.com/Aimang2002/operations/internal/core"
)

// GrantMigration names a token or an agent whose stored grant received a
// permission appended to the vocabulary.
type GrantMigration struct {
	Kind       core.PrincipalKind
	ID         string
	Name       string
	Template   string
	Permission core.Permission
}

// templateBefore is a template's permission list before perm was appended
// to it.
func templateBefore(perms []core.Permission, perm core.Permission) []core.Permission {
	return slices.DeleteFunc(slices.Clone(perms), func(p core.Permission) bool { return p == perm })
}

// sameSet reports whether a and b hold the same permissions.
func sameSet(a, b []core.Permission) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(slices.Compact(x), slices.Compact(y))
}

// widen appends perm to the statement that is exactly the template's
// allow-on-everything statement as it was before perm existed; it reports
// whether it changed anything. Grants edited by hand are left alone.
func widen(stmts []core.Statement, before []core.Permission, perm core.Permission) ([]core.Statement, bool) {
	for i, st := range stmts {
		if st.Effect != core.EffectAllow || !st.Resources.All || !st.Conditions.IsZero() {
			continue
		}
		if slices.Contains(st.Permissions, perm) {
			return stmts, false
		}
		if sameSet(st.Permissions, before) {
			out := slices.Clone(stmts)
			out[i].Permissions = append(slices.Clone(st.Permissions), perm)
			return out, true
		}
	}
	return stmts, false
}

// MigrateHostRead gives host:read (SPEC-0008, vocabulary version 4) to the
// tokens and agents created from a template that now holds it: read,
// operate and admin tokens, ai_ops and ai_observer agents. Only a grant
// still equal to its template is widened; revoked tokens and deleted
// agents are skipped. It is idempotent.
func (s *Service) MigrateHostRead(ctx context.Context) ([]GrantMigration, error) {
	perm := core.PermHostRead
	var out []GrantMigration
	toks, err := s.opts.Store.ListTokens(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range toks {
		if !t.RevokedAt.IsZero() {
			continue
		}
		cur, ok := core.TemplatePermissions(t.Template)
		if !ok || !slices.Contains(cur, perm) {
			continue
		}
		stmts, changed := widen(t.Statements, templateBefore(cur, perm), perm)
		if !changed {
			continue
		}
		if err := s.opts.Store.SetTokenGrant(ctx, t.ID, stmts, t.Template); err != nil {
			return out, err
		}
		out = append(out, GrantMigration{Kind: core.PrincipalToken, ID: t.ID, Name: t.Name, Template: t.Template, Permission: perm})
	}
	agents, err := s.opts.Store.ListAgents(ctx)
	if err != nil {
		return out, err
	}
	for _, a := range agents {
		if !a.DeletedAt.IsZero() {
			continue
		}
		tmpl := core.AgentTemplateStatements(a.Template)
		if len(tmpl) == 0 || !slices.Contains(tmpl[0].Permissions, perm) {
			continue
		}
		stmts, changed := widen(a.Statements, templateBefore(tmpl[0].Permissions, perm), perm)
		if !changed {
			continue
		}
		a.Statements = stmts
		a.UpdatedAt = s.opts.Clock.Now()
		if err := s.opts.Store.UpdateAgent(ctx, a); err != nil {
			return out, err
		}
		out = append(out, GrantMigration{Kind: core.PrincipalAgent, ID: a.ID, Name: a.Name, Template: a.Template, Permission: perm})
	}
	return out, nil
}
