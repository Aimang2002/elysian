package boot

import (
	"strconv"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// readiness decides whether a unit counts as ready for a boot session.
//
//   - since is when this boot's start step for the unit began (zero when no
//     boot job started it, for example it was already running). Only state
//     observed after it counts: the instance must have started after since,
//     a oneshot's exit must have happened after since.
//   - With a health check the unit must run and be healthy; starting and
//     unknown are not healthy.
//   - Without one the instance must have kept running for stable.
//
// When the unit is running but not yet past the stability window, wait is
// how long until it would be.
func readiness(st core.Status, hasHealth bool, since, now time.Time, stable time.Duration) (ready bool, wait time.Duration) {
	if st.Phase == core.PhaseExited && st.Completed {
		if !since.IsZero() && (st.Exit == nil || st.Exit.At.Before(since)) {
			return false, 0 // the previous run's exit, not this boot's
		}
		return true, 0
	}
	if st.Phase != core.PhaseRunning || st.RunsToCompletion {
		return false, 0 // a oneshot is ready only once this boot's run completed
	}
	if !since.IsZero() && st.StartedAt.Before(since) {
		return false, 0 // an instance from before this boot started the unit
	}
	if hasHealth {
		return st.Health == core.HealthHealthy, 0
	}
	if up := now.Sub(st.StartedAt); up < stable {
		return false, stable - up
	}
	return true, 0
}

// notReadyReason explains, at the settle timeout, why a unit that did not
// fail to start and whose dependencies did not fail is still not ready.
func notReadyReason(st core.Status, hasHealth bool, since time.Time) (string, map[string]string) {
	params := map[string]string{"phase": string(st.Phase), "health": string(st.Health)}
	if st.ProviderUnavailable || st.ReasonCode == core.ReasonDockerUnavailable {
		return core.BootProviderUnavailable, map[string]string{"detail": st.ReasonParams["detail"]}
	}
	fresh := since.IsZero() || !st.StartedAt.Before(since)
	if hasHealth && st.Phase == core.PhaseRunning && fresh && (st.Health == core.HealthStarting || st.Health == core.HealthUnknown) {
		return core.BootStillStarting, map[string]string{"health": string(st.Health)}
	}
	if !hasHealth && !st.RunsToCompletion {
		switch {
		case st.Phase == core.PhaseBackoff, st.Phase == core.PhaseFailed,
			st.Phase == core.PhaseExited && !st.Completed,
			st.Phase == core.PhaseRunning && fresh:
			return core.BootUnstable, map[string]string{"phase": string(st.Phase), "restarts": strconv.Itoa(st.Restarts)}
		}
	}
	return core.BootNotReady, params
}
