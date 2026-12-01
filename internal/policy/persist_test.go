package policy

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/store/sqlite"
)

// TestStatePersists: the automation switch and the budgets survive a
// restart of the panel (a new switch and ledger on the same database).
func TestStatePersists(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "ops.db")
	c := &clock{now: time.Date(2026, 11, 30, 12, 0, 0, 0, cst)}
	open := func() (*sqlite.Store, Builtin) {
		st, err := sqlite.Open(ctx, path, c)
		if err != nil {
			t.Fatal(err)
		}
		l, err := NewLedger(ctx, st, c)
		if err != nil {
			t.Fatal(err)
		}
		sw, err := NewSwitch(ctx, st, c)
		if err != nil {
			t.Fatal(err)
		}
		return st, Builtin{Clock: c, Location: cst, Usage: l, Automation: sw}
	}
	st, b := open()
	tok := tokenWith(cond(core.PermUnitsControl, core.EffectAllow, core.Conditions{MaxPerHour: 1, CooldownPerUnit: core.Duration(time.Hour)}))
	if d := charge(t, b, ask(tok, core.PermUnitsControl, proc)); d.Effect != core.EffectAllow {
		t.Fatalf("first %+v", d)
	}
	if _, _, err := b.Automation.Set(ctx, true, tok, "pulled"); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	st, b = open()
	defer st.Close()
	if s := b.Automation.State(); !s.Paused || s.By != tok.String() || s.Reason != "pulled" {
		t.Fatalf("switch after restart %+v", s)
	}
	_, _, _ = b.Automation.Set(ctx, false, core.Principal{Kind: core.PrincipalUser, ID: "u"}, "")
	d, _ := b.Decide(ctx, ask(tok, core.PermUnitsControl, docker))
	if d.Effect != core.EffectDeny || d.ReasonCode != core.ReasonBudgetExhausted {
		t.Fatalf("budget after restart %+v", d)
	}
	c.add(time.Hour)
	if d, _ := b.Decide(ctx, ask(tok, core.PermUnitsControl, proc)); d.Effect != core.EffectAllow {
		t.Fatalf("after the hour %+v", d)
	}
}
