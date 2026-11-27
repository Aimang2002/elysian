package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/registry"
)

// applyAccessPath returns the access_path of the spec an apply writes, so
// that the policy can tell whether the attribute is being dropped (nil for
// the other actions).
func applyAccessPath(req core.JobRequest, views map[string]registry.View, targets []core.UnitID) *bool {
	if req.Action != core.ActionApply || req.Spec == nil {
		return nil
	}
	ap := req.Spec.Spec.AccessPath
	return &ap
}

// checkAccessPathAdmin allows setting access_path only from an admin user
// session or the local channel (SPEC-0005 3.4): it turns a unit into the
// deployment's access path, which is an admin decision. Keeping it on an
// unrelated edit needs no admin.
func (e *Engine) checkAccessPathAdmin(ctx context.Context, principal core.Principal, spec *core.Unit) error {
	if spec == nil || !spec.Spec.AccessPath {
		return nil
	}
	id := spec.ID(e.opts.Units.Node())
	if cur, ok := e.opts.Units.Get(id); ok && cur.Unit.Spec.AccessPath {
		return nil
	}
	if principal.Kind == core.PrincipalUser && principal.Role == core.RoleAdmin {
		return nil
	}
	return core.NewError(core.CodeForbidden, "only an admin session or the local channel can mark a unit as the access path").
		WithDetail("permission", string(core.PermUnitsEdit))
}

// cancelRestore cancels a pending automatic restore of a unit (a manual
// start does); providers without a scheduler have nothing pending.
func (e *Engine) cancelRestore(ctx context.Context, p core.Provider, v registry.View) {
	s, ok := p.(core.RestoreScheduler)
	if !ok {
		return
	}
	if err := s.CancelRestore(ctx, v.Ref()); err != nil {
		e.log.Warn("cancel pending restore", "unit", v.ID, "err", err)
	}
}

// scheduleRestore asks the provider's own system to start the unit again
// after the requested delay (ADR-0013 section 4). The job records the
// timer's name and firing time.
func (e *Engine) scheduleRestore(ctx context.Context, p core.Provider, v registry.View) error {
	j := jobFrom(ctx)
	if j == nil || j.RestoreIn.D() <= 0 {
		return nil
	}
	s, ok := p.(core.RestoreScheduler)
	if !ok {
		return core.Errorf(core.CodeUnsupported, "the %s provider cannot restore a unit on its own", v.Unit.Spec.Provider).
			WithHint("auto-restore needs a provider that schedules the start itself (systemd)")
	}
	r, err := s.ScheduleRestore(ctx, v.Ref(), j.RestoreIn.D())
	if err != nil {
		return fmt.Errorf("schedule automatic restore: %w", err)
	}
	j.Restore = &r
	return nil
}

// restartWithWatchdog restarts an access path unit atomically on the
// server (stop, start, wait for recovery) and starts it once more when it
// does not come back within the timeout. A failed recovery fails the job
// while the unit stays "should run", so the provider's supervision keeps
// trying (ADR-0013 section 3).
func (e *Engine) restartWithWatchdog(ctx context.Context, p core.Provider, v registry.View) error {
	if err := p.Stop(ctx, v.Ref(), core.StopOptions{}); err != nil {
		return fmt.Errorf("stop before restart: %w", err)
	}
	var last error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt == 1 {
			e.log.Warn("access path did not recover; starting it again", "unit", v.ID, "err", last)
		}
		if err := p.Start(ctx, v.Ref(), core.StartOptions{}); err != nil {
			last = err
			continue
		}
		last = e.waitRecovered(ctx, p, v, e.opts.AccessRecovery)
		if last == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	// The unit keeps "should run": the provider's supervision goes on
	// retrying (ADR-0010), so a failed watchdog never parks the way in
	// as "stopped".
	return &core.StepError{Code: core.ReasonAccessPathRecoveryFailed, Params: map[string]string{"unit": v.ID.String()},
		Msg: fmt.Sprintf("access path %s did not recover after a restart and one more start: %v", v.ID, last)}
}

// waitRecovered waits up to timeout for the provider's recovery judgement
// and, when the unit configures one, for its local HTTP probe.
func (e *Engine) waitRecovered(ctx context.Context, p core.Provider, v registry.View, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var last error
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			if last == nil {
				last = fmt.Errorf("no recovery within %s", timeout)
			}
			return last
		}
		attemptCtx, cancel := context.WithTimeout(ctx, remaining)
		err := error(nil)
		if rc, ok := p.(core.RecoveryChecker); ok {
			err = rc.CheckRecovery(attemptCtx, v.Ref())
		}
		if err == nil && v.Unit.Spec.AccessCheck != nil {
			err = checkAccess(attemptCtx, *v.Unit.Spec.AccessCheck)
		}
		cancel()
		if err == nil {
			return nil
		}
		last = err
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(e.opts.RecoveryPoll):
		}
	}
}

// checkAccess runs one access_check probe: the local HTTP endpoint must
// answer and its JSON must satisfy the named judgement.
func checkAccess(ctx context.Context, c core.AccessCheck) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.HTTP, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 3 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("access check %s: %w", c.HTTP, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("access check %s: HTTP %d", c.HTTP, res.StatusCode)
	}
	switch c.Expect {
	case "frp_all_running":
		return frpAllRunning(res.Body)
	default:
		return fmt.Errorf("unknown access check %q", c.Expect)
	}
}

// frpAllRunning is the built-in judgement frp_all_running: the frpc admin
// API lists its proxies by protocol (tcp, udp, http, https, stcp, xtcp,
// sudp), each with a status; every proxy must be "running" and there must
// be at least one.
func frpAllRunning(r interface{ Read([]byte) (int, error) }) error {
	var doc map[string]json.RawMessage
	if err := json.NewDecoder(r).Decode(&doc); err != nil {
		return fmt.Errorf("frpc admin API: %w", err)
	}
	type proxy struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	total, running := 0, 0
	for _, raw := range doc {
		var list []proxy
		if err := json.Unmarshal(raw, &list); err != nil {
			continue // not a proxy list (a field such as "version")
		}
		for _, p := range list {
			if p.Name == "" && p.Status == "" {
				continue
			}
			total++
			if p.Status == "running" {
				running++
			}
		}
	}
	if total == 0 {
		return fmt.Errorf("frpc admin API reports no proxies")
	}
	if running != total {
		return fmt.Errorf("frpc: %d of %d proxies are running", running, total)
	}
	return nil
}
