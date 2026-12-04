package auth

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Aimang2002/hearth/internal/core"
)

func newGateService(t *testing.T, lim LoginLimits) (*Service, *testClock) {
	t.Helper()
	s, clk := newService(t)
	s.gate = newLoginGate(clk, lim)
	return s, clk
}

// TestLoginGatePerSource: SPEC-0013 A1.1, 2 checks a second with a burst
// of 10 per address: of 50 attempts within one second 10 are checked, the
// other 40 are rate_limited at once. Refused attempts do not count towards
// the lockout.
func TestLoginGatePerSource(t *testing.T) {
	ctx := context.Background()
	s, clk := newGateService(t, LoginLimits{Concurrency: 4})
	if _, err := s.CreateUser(ctx, "alice", "correct horse battery", core.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	ok, limited := 0, 0
	for i := 0; i < 50; i++ {
		_, _, err := s.Login(ctx, "alice", "correct horse battery", "203.0.113.9")
		switch {
		case err == nil:
			ok++
		case core.IsCode(err, core.CodeRateLimited):
			limited++
		default:
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if ok != 10 || limited != 40 {
		t.Fatalf("%d checked, %d limited", ok, limited)
	}
	// Refused attempts are not failures: with a burst of 3, three wrong
	// passwords are checked and 20 more are refused; 5 checked failures
	// would lock the address, these do not.
	s2, _ := newGateService(t, LoginLimits{Burst: 3, Concurrency: 4})
	if _, err := s2.CreateUser(ctx, "bob", "correct horse battery", core.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 23; i++ {
		_, _, err := s2.Login(ctx, "bob", "wrong-password", "203.0.113.11")
		if want := core.CodeRateLimited; i >= 3 && !core.IsCode(err, want) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, locked := s2.limiter.Locked("203.0.113.11"); locked {
		t.Fatal("refused attempts locked the address")
	}
	clk.Advance(5 * time.Second)
	if _, _, err := s.Login(ctx, "alice", "correct horse battery", "203.0.113.12"); err != nil {
		t.Fatalf("another address: %v", err)
	}
}

// TestLoginGateBurstThenRate: with the lockout out of the way, the 11th
// check of one address within a second is refused and carries
// retry_after_seconds; half a second later one more passes.
func TestLoginGateBurstThenRate(t *testing.T) {
	clk := &testClock{now: time.Now()}
	g := newLoginGate(clk, LoginLimits{Concurrency: 4})
	for i := 0; i < 10; i++ {
		done, err := g.enter("198.51.100.1")
		if err != nil {
			t.Fatalf("check %d: %v", i, err)
		}
		done()
	}
	_, err := g.enter("198.51.100.1")
	ce, ok := err.(*core.Error)
	if !ok || ce.Code != core.CodeRateLimited || ce.Details["retry_after_seconds"] == nil {
		t.Fatalf("11th check: %v", err)
	}
	clk.Advance(500 * time.Millisecond)
	if done, err := g.enter("198.51.100.1"); err != nil {
		t.Fatalf("after refill: %v", err)
	} else {
		done()
	}
	if n := g.takeRefused(); n != 1 {
		t.Fatalf("refused %d", n)
	}
	if n := g.takeRefused(); n != 0 {
		t.Fatalf("refused again %d", n)
	}
}

// TestLoginGateGlobal: SPEC-0013 A1.2, 10 checks a second for all
// addresses together; a source that logged in successfully before is not
// counted against it, so the owner gets in during a flood.
func TestLoginGateGlobal(t *testing.T) {
	clk := &testClock{now: time.Now()}
	g := newLoginGate(clk, LoginLimits{Concurrency: 4})
	g.succeeded("192.0.2.200")
	passed := 0
	for i := 0; i < 200; i++ {
		if done, err := g.enter(fmt.Sprintf("192.0.2.%d", i)); err == nil {
			passed++
			done()
		}
	}
	if passed != 10 {
		t.Fatalf("passed %d of 200 sources, want 10", passed)
	}
	if done, err := g.enter("192.0.2.200"); err != nil {
		t.Fatalf("known source refused: %v", err)
	} else {
		done()
	}
	clk.Advance(time.Second)
	passed = 0
	for i := 0; i < 50; i++ {
		if done, err := g.enter(fmt.Sprintf("192.0.2.%d", i)); err == nil {
			passed++
			done()
		}
	}
	if passed != 10 {
		t.Fatalf("after a second: passed %d", passed)
	}
}

// TestLoginGateConcurrency: SPEC-0013 A1.2, at most Concurrency checks at
// a time; one more is refused at once, not queued.
func TestLoginGateConcurrency(t *testing.T) {
	clk := &testClock{now: time.Now()}
	g := newLoginGate(clk, LoginLimits{Concurrency: 2})
	d1, err1 := g.enter("a")
	d2, err2 := g.enter("b")
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	start := time.Now()
	if _, err := g.enter("c"); !core.IsCode(err, core.CodeRateLimited) {
		t.Fatalf("third concurrent check: %v", err)
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("the refusal waited")
	}
	d1()
	if d3, err := g.enter("c"); err != nil {
		t.Fatalf("after one ended: %v", err)
	} else {
		d3()
	}
	d2()
	if DefaultLoginConcurrency() < 1 {
		t.Fatal("default concurrency below 1")
	}
}

// TestLoginGateUnknownUser: SPEC-0013 A1.3, an unknown username goes
// through the same gate and the same (dummy) hash as a known one.
func TestLoginGateUnknownUser(t *testing.T) {
	ctx := context.Background()
	s, _ := newGateService(t, LoginLimits{Burst: 3, Concurrency: 4})
	for i := 0; i < 3; i++ {
		if _, _, err := s.CheckPassword(ctx, "nobody", "whatever-password", "src-u"); !core.IsCode(err, core.CodeUnauthenticated) {
			t.Fatalf("unknown user %d: %v", i, err)
		}
	}
	if _, _, err := s.CheckPassword(ctx, "nobody", "whatever-password", "src-u"); !core.IsCode(err, core.CodeRateLimited) {
		t.Fatalf("unknown user over the burst: %v", err)
	}
}

// TestLoginGateBounded: the per-source and known-source tables stay under
// their bounds whatever the number of addresses.
func TestLoginGateBounded(t *testing.T) {
	clk := &testClock{now: time.Now()}
	g := newLoginGate(clk, LoginLimits{GlobalRate: 1e9, Concurrency: 4})
	for i := 0; i < 3*maxSourceBuckets; i++ {
		src := fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255)
		if done, err := g.enter(src); err == nil {
			done()
		}
		if i%7 == 0 {
			g.succeeded(src)
		}
	}
	if n, k := g.size(); n > maxSourceBuckets || k > maxKnownSources {
		t.Fatalf("tables %d sources, %d known", n, k)
	}
}
