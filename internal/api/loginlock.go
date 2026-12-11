package api

import (
	"context"
	"time"

	"github.com/Aimang2002/elysian/internal/auth"
	"github.com/Aimang2002/elysian/internal/core"
)

// loginSummaryEvery is how often RunLoginSummaries looks for ended locks.
const loginSummaryEvery = 30 * time.Second

// FlushLoginSummaries records the login attempts locked sources made that
// were only counted (SPEC-0012 3.2): one auth.failed event and one audit
// entry (action auth.login, result suppressed) per lock, with
// suppressed: N.
func (s *Server) FlushLoginSummaries(ctx context.Context) {
	for _, sum := range s.d.Auth.LockSummaries() {
		data := map[string]any{"username": sum.Username, "source": sum.Source, "locked": true, "suppressed": sum.Suppressed,
			"locked_until": sum.LockedUntil.UTC().Format(time.RFC3339)}
		s.d.Bus.Publish(core.Event{Type: core.EventAuthFailed, Data: data})
		entry := core.AuditEntry{Time: s.d.Clock.Now(), Principal: core.Principal{Kind: core.PrincipalUser, ID: "-", Name: sum.Username},
			Action: "auth.login", Result: "suppressed", Details: map[string]any{"source": sum.Source, "suppressed": sum.Suppressed,
				"locked_until": sum.LockedUntil.UTC().Format(time.RFC3339)}}
		actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		if err := s.d.State.AppendAudit(actx, entry); err != nil {
			s.log.Error("append login summary", "source", sum.Source, "err", err)
		}
		cancel()
		s.log.Info("login attempts during a lock", "source", sum.Source, "suppressed", sum.Suppressed)
	}
}

// RunLoginSummaries calls FlushLoginSummaries every 30 seconds until ctx
// is done, and once more at the end. Each time it also logs, as one
// warning, how many attempts the login limits refused (SPEC-0013 A1), and
// one warning per in-memory table that dropped entries at its bound (A4).
func (s *Server) RunLoginSummaries(ctx context.Context) {
	t := s.d.Clock.NewTicker(loginSummaryEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.FlushLoginSummaries(context.WithoutCancel(ctx))
			s.logLoginRefusals()
			s.logEvictions()
			return
		case <-t.C():
			s.FlushLoginSummaries(ctx)
			s.logLoginRefusals()
			s.logEvictions()
		}
	}
}

// logLoginRefusals logs the number of password checks the login limits
// refused since the last call, if any.
func (s *Server) logLoginRefusals() {
	if n := s.d.Auth.TakeLoginRefusals(); n > 0 {
		s.log.Warn("login attempts refused by the login limits", "count", n)
	}
}

// logEvictions logs one warning per in-memory table (the login tables and
// the general rate limiter) that dropped entries at its bound since the
// last call.
func (s *Server) logEvictions() {
	evs := s.d.Auth.TakeEvictions()
	if n := s.limiter.takeEvicted(); n > 0 {
		evs = append(evs, auth.TableEviction{Table: "rate_limit", Dropped: n, Limit: maxRateBuckets})
	}
	for _, e := range evs {
		s.log.Warn("in-memory table full: least recently used entries dropped", "table", e.Table, "dropped", e.Dropped, "limit", e.Limit)
	}
}
