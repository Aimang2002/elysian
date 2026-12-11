package app

import (
	"log/slog"
	"runtime/debug"

	"github.com/Aimang2002/elysian/internal/config"
)

// SetMemoryLimit sets the Go runtime's soft memory limit to
// memory_limit_mib (SPEC-0013 A4) unless the GOMEMLIMIT environment
// variable is set, which the runtime has applied already and which wins.
// It logs what applies and returns the limit in bytes. It changes the
// whole process, so only `elysian serve` calls it.
func SetMemoryLimit(cfg config.Config, getenv func(string) string, log *slog.Logger) int64 {
	if v := getenv("GOMEMLIMIT"); v != "" {
		limit := debug.SetMemoryLimit(-1)
		log.Info("soft memory limit from GOMEMLIMIT", "GOMEMLIMIT", v, "bytes", limit)
		return limit
	}
	limit := int64(cfg.MemoryLimitMiB) << 20
	debug.SetMemoryLimit(limit)
	log.Info("soft memory limit set", "mib", cfg.MemoryLimitMiB)
	return limit
}
