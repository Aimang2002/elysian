package systemd

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// CheckRecovery implements core.RecoveryChecker: the unit is back when it
// is active and has kept running for the stable period (ADR-0013 section
// 3). It respects the context's deadline, so the job's watchdog decides how
// long to wait.
func (p *Provider) CheckRecovery(ctx context.Context, ref core.Ref) error {
	u := p.remember(ref)
	first, err := p.Observe(ctx, ref)
	if err != nil {
		return err
	}
	if first.Phase != core.PhaseRunning {
		return fmt.Errorf("unit %s is %s, not running", u.Unit, first.Phase)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(p.opts.RecoveryStable):
	}
	second, err := p.Observe(ctx, ref)
	if err != nil {
		return err
	}
	if second.Phase != core.PhaseRunning {
		return fmt.Errorf("unit %s went to %s", u.Unit, second.Phase)
	}
	if !second.StartedAt.IsZero() && !second.StartedAt.Equal(first.StartedAt) {
		// Restarted meanwhile: the stable period has to start over.
		return fmt.Errorf("unit %s restarted while recovering", u.Unit)
	}
	return nil
}

// ScheduleRestore implements core.RestoreScheduler with a transient systemd
// timer, exactly as ADR-0013 section 4 specifies:
//
//	systemd-run --user --on-active=<N>m --unit=ops-restore-<unit> \
//	    systemctl --user start <unit>
//
// The timer lives in systemd, not in the panel, so the start happens even
// if the panel is stopped or crashes in between. The timer runs in the
// user manager, so only user units can be restored this way.
func (p *Provider) ScheduleRestore(ctx context.Context, ref core.Ref, d time.Duration) (core.Restore, error) {
	u := p.remember(ref)
	if u.Scope != ScopeUser {
		return core.Restore{}, core.Errorf(core.CodeUnsupported, "unit %s is a system unit; automatic restore is only available for user units", u.Unit).
			WithHint("stop it without an automatic restore, or start it again by hand")
	}
	if d <= 0 {
		return core.Restore{}, core.NewError(core.CodeInvalidArgument, "the restore delay must be positive")
	}
	timer := restoreTimerName(u.Unit)
	// systemd-run takes whole seconds; round up so the delay is never
	// shorter than asked for.
	secs := int64((d + time.Second - 1) / time.Second)
	args := []string{"--user", fmt.Sprintf("--on-active=%ds", secs), "--unit=" + timer,
		p.opts.Systemctl, "--user", "start", u.Unit}
	ctx, cancel := context.WithTimeout(ctx, p.opts.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.opts.SystemdRun, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return core.Restore{}, core.Errorf(core.CodeConflict, "systemd-run failed: %v: %s", err, strings.TrimSpace(stderr.String())).
			WithHint("auto-restore needs systemd-run on the machine")
	}
	at := p.opts.Clock.Now().Add(d)
	p.log.Info("scheduled an automatic restore", "unit", u.Unit, "timer", timer, "at", at)
	return core.Restore{Timer: timer, At: at}, nil
}

// CancelRestore implements core.RestoreScheduler: stopping the transient
// timer removes it; a timer that does not exist is not an error.
func (p *Provider) CancelRestore(ctx context.Context, ref core.Ref) error {
	u := p.remember(ref)
	timer := restoreTimerName(u.Unit)
	ctx, cancel := context.WithTimeout(ctx, p.opts.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.opts.Systemctl, "--user", "stop", timer+".timer")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			// "Unit ... not loaded" is the normal answer when nothing is
			// pending; any other failure is worth reporting.
			msg := stderr.String()
			if strings.Contains(msg, "not loaded") || strings.Contains(msg, "not found") || strings.Contains(msg, "No such file") {
				return nil
			}
		}
		return core.Errorf(core.CodeConflict, "cancel automatic restore: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// restoreTimerName is the transient timer of a unit's automatic restore.
func restoreTimerName(unit string) string {
	name := strings.TrimSuffix(unit, ".service")
	name = strings.ReplaceAll(name, "@", "-")
	return "ops-restore-" + name
}
