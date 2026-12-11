package api

import (
	"fmt"
	"testing"

	"github.com/Aimang2002/elysian/internal/core"
)

// TestRateLimiterBounded (SPEC-0013 A4): the general rate limiter keeps at
// most maxRateBuckets keys however many addresses send requests, and
// counts what it dropped.
func TestRateLimiterBounded(t *testing.T) {
	l := newRateLimiter(20, 60, core.SystemClock{})
	for i := range 100_000 {
		l.allow(fmt.Sprintf("ip:10.%d.%d.%d", i>>16&255, i>>8&255, i&255))
	}
	if n := l.size(); n != maxRateBuckets {
		t.Fatalf("size %d", n)
	}
	if n := l.takeEvicted(); n != 100_000-maxRateBuckets {
		t.Fatalf("evicted %d", n)
	}
	// A key that keeps coming stays limited: it is never the least
	// recently used one.
	for i := range 200 {
		l.allow("token:t1")
		l.allow(fmt.Sprintf("ip:10.9.%d.%d", i>>8&255, i&255))
	}
	if l.allow("token:t1") {
		t.Fatal("a busy key was forgotten and refilled")
	}
}
