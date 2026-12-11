package jobs

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/bounded"
	"github.com/Aimang2002/elysian/internal/core"
)

type fixedClock struct{ now time.Time }

func (c *fixedClock) Now() time.Time { return c.now }
func (c *fixedClock) AfterFunc(d time.Duration, f func()) core.Timer {
	return core.SystemClock{}.AfterFunc(d, f)
}
func (c *fixedClock) NewTicker(d time.Duration) core.Ticker { return core.SystemClock{}.NewTicker(d) }

// TestPlansBounded (SPEC-0013 A4): dry runs from a flood keep at most
// maxPlans plan ids; the oldest is dropped (it answers "expired") and one
// warning counts the drops; expired plans go first.
func TestPlansBounded(t *testing.T) {
	var buf bytes.Buffer
	clk := &fixedClock{now: time.Now()}
	e := &Engine{opts: Options{Clock: clk}, log: slog.New(slog.NewTextHandler(&buf, nil)), plans: bounded.New[string, planRecord](maxPlans)}
	p := core.Principal{Kind: core.PrincipalToken, ID: "t1"}
	first := e.rememberPlan(p, "h")
	for range maxPlans + 499 {
		e.rememberPlan(p, "h")
	}
	if n := e.plans.Len(); n != maxPlans {
		t.Fatalf("plans %d", n)
	}
	if e.checkPlan(p, first, "h") != core.PlanExpired {
		t.Fatal("the oldest plan was kept")
	}
	if c := strings.Count(buf.String(), "in-memory table full"); c != 1 || !strings.Contains(buf.String(), "dropped=1") {
		t.Fatalf("log:\n%s", buf.String())
	}
	// After PlanTTL every plan is expired: the next one clears them all.
	clk.now = clk.now.Add(core.PlanTTL + time.Second)
	last := e.rememberPlan(p, "h")
	if e.plans.Len() != 1 || e.checkPlan(p, last, "h") != core.PlanValid {
		t.Fatalf("after expiry: %d plans", e.plans.Len())
	}
}
