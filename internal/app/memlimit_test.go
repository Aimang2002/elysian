package app

import (
	"log/slog"
	"runtime/debug"
	"testing"

	"github.com/Aimang2002/elysian/internal/config"
)

// TestSetMemoryLimit: memory_limit_mib applies (default 256 MiB) unless
// GOMEMLIMIT is set (SPEC-0013 A4).
func TestSetMemoryLimit(t *testing.T) {
	prev := debug.SetMemoryLimit(-1)
	t.Cleanup(func() { debug.SetMemoryLimit(prev) })
	log := slog.New(slog.DiscardHandler)
	cfg := config.Default("/tmp/x")
	none := func(string) string { return "" }
	if got := SetMemoryLimit(cfg, none, log); got != 256<<20 || debug.SetMemoryLimit(-1) != 256<<20 {
		t.Fatalf("default limit %d", got)
	}
	cfg.MemoryLimitMiB = 512
	if got := SetMemoryLimit(cfg, none, log); got != 512<<20 || debug.SetMemoryLimit(-1) != 512<<20 {
		t.Fatalf("configured limit %d", got)
	}
	// An explicit GOMEMLIMIT (applied by the runtime at start) is kept.
	debug.SetMemoryLimit(300 << 20)
	env := func(k string) string {
		if k == "GOMEMLIMIT" {
			return "300MiB"
		}
		return ""
	}
	if got := SetMemoryLimit(cfg, env, log); got != 300<<20 || debug.SetMemoryLimit(-1) != 300<<20 {
		t.Fatalf("GOMEMLIMIT overridden: %d", got)
	}
}
