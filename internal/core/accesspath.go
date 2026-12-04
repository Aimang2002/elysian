package core

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// AccessPathLevel is the deployment's policy for the access path units
// (ADR-0013): whether they may be closed remotely, and by whom. It is set
// only in the configuration file (policy.access_path); no API can change it.
type AccessPathLevel string

// The three levels.
const (
	// AccessPathLocked refuses every attempt to close an access path unit,
	// whoever asks and through whichever API; the operator must use the
	// machine's own console (systemctl --user stop).
	AccessPathLocked AccessPathLevel = "locked"
	// AccessPathConfirm (the default) lets an admin session close one after
	// typing its name; tokens additionally need access_path:close.
	AccessPathConfirm AccessPathLevel = "confirm"
	// AccessPathOff treats access path units like ordinary protected ones.
	AccessPathOff AccessPathLevel = "off"
)

// ParseAccessPathLevel parses the configuration value.
func ParseAccessPathLevel(s string) (AccessPathLevel, error) {
	switch AccessPathLevel(s) {
	case AccessPathLocked, AccessPathConfirm, AccessPathOff:
		return AccessPathLevel(s), nil
	}
	return "", fmt.Errorf("policy.access_path must be locked, confirm or off, not %q", s)
}

// AccessCheck is the optional local HTTP probe that decides whether an
// access path unit has recovered (ADR-0013 section 3): the URL is asked and
// its JSON answer must satisfy Expect.
type AccessCheck struct {
	// HTTP is the URL, typically a loopback frpc admin endpoint such as
	// http://127.0.0.1:7400/api/status.
	HTTP string `yaml:"http" json:"http"`
	// Expect is a built-in judgement name; frp_all_running requires every
	// proxy the frpc admin API reports to be "running".
	Expect string `yaml:"expect" json:"expect"`
}

// KnownAccessChecks lists the built-in judgements.
var KnownAccessChecks = []string{"frp_all_running"}

// Validate checks the access check.
func (a AccessCheck) Validate() error {
	if a.HTTP == "" {
		return NewError(CodeInvalidArgument, "access_check.http is required")
	}
	if a.Expect == "" {
		return NewError(CodeInvalidArgument, "access_check.expect is required")
	}
	if !slices.Contains(KnownAccessChecks, a.Expect) {
		return Errorf(CodeInvalidArgument, "unknown access_check.expect %q (known: %v)", a.Expect, KnownAccessChecks)
	}
	return nil
}

// Restore is a scheduled automatic start of a unit, held by the provider's
// own system (systemd), not by the panel process (ADR-0013 section 4).
type Restore struct {
	// Timer names the provider's timer/scheduled job.
	Timer string `json:"timer"`
	// At is when it fires.
	At time.Time `json:"at"`
}

// RecoveryChecker is implemented by providers that can tell whether a unit
// has recovered after a restart (ADR-0013 section 3). CheckRecovery returns
// nil once the unit is back for good (systemd: active and running for a
// stable period), and an error with a reason otherwise; it must respect the
// context's deadline.
type RecoveryChecker interface {
	CheckRecovery(ctx context.Context, ref Ref) error
}

// RestoreScheduler is implemented by providers that can schedule a start
// outside the panel's own process (ADR-0013 section 4): systemd creates a
// transient timer with systemd-run --user, so the start happens even if the
// panel is stopped or crashes in between.
type RestoreScheduler interface {
	// ScheduleRestore arranges for the unit to be started after d and
	// returns the timer's name and firing time.
	ScheduleRestore(ctx context.Context, ref Ref, d time.Duration) (Restore, error)
	// CancelRestore cancels a pending restore of the unit (a manual start
	// does); no error when nothing is pending.
	CancelRestore(ctx context.Context, ref Ref) error
}

// closingActions are the actions that can take an access path away: stopping,
// disabling and deleting it (ADR-0013 section 2). Restarting is allowed.
var closingActions = []Action{ActionStop, ActionDisable, ActionDelete}

// ClosesAccessPath reports whether a request on a unit with access_path
// could close the channel. applyAccessPath is the access_path of the spec
// being written by an apply (nil for other actions): dropping it from true
// to false is a close too.
func ClosesAccessPath(action Action, applyAccessPath *bool) bool {
	if slices.Contains(closingActions, action) {
		return true
	}
	if action == ActionApply && applyAccessPath != nil && !*applyAccessPath {
		return true
	}
	return false
}

// AccessPathSpecChanges lists the fields an edit of an access path unit
// changes that could take the channel away (SPEC-0013 B3): the
// access_path mark itself, the provider, start on boot (enabled), and the
// provider's own section (spec.systemd, spec.docker, spec.process: which
// object the unit manages and how it runs). before is the unit as it is
// now. Such an edit counts as a close (ClosesAccessPath): at the locked
// level nobody may make it through the API. Everything else (title,
// group, tags, health check, dependencies, links, notification and
// repair settings, access_check) stays editable.
func AccessPathSpecChanges(before, after Unit) []string {
	if !before.Spec.AccessPath {
		return nil
	}
	var out []string
	if !after.Spec.AccessPath {
		out = append(out, "spec.access_path")
	}
	if after.Spec.Provider != before.Spec.Provider {
		out = append(out, "spec.provider")
	}
	if after.Spec.Enabled != before.Spec.Enabled {
		out = append(out, "spec.enabled")
	}
	keys := map[string]bool{}
	for k := range before.Spec.Config {
		keys[k] = true
	}
	for k := range after.Spec.Config {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	slices.Sort(sorted)
	for _, k := range sorted {
		if !sameValue(before.Spec.Config[k], after.Spec.Config[k]) {
			out = append(out, "spec."+k)
		}
	}
	return out
}

// sameValue compares two decoded YAML or JSON values by their JSON form,
// so that 5 and 5.0 or a missing and a null value count as the same.
func sameValue(a, b any) bool {
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(ja) == string(jb)
}

// ClosableAccessPath reports whether principal may close an access path
// unit at the deployment's level (ADR-0013 section 2). It is the rule the
// policy hook applies, exposed so that the interface can show the actions
// the caller really has; the policy remains the authority.
func ClosableAccessPath(level AccessPathLevel, principal Principal, statements []Statement, ids []UnitID) (bool, string) {
	if level == AccessPathOff {
		return true, ""
	}
	if level == AccessPathLocked {
		return false, ReasonAccessPathLocked
	}
	// confirm: an admin session or the local channel after typing the name;
	// tokens and agents only with access_path:close.
	if principal.Kind == PrincipalUser && principal.Role == RoleAdmin {
		return true, ""
	}
	if g := CheckStatements(statements, PermAccessPathClose, ids); !g.Allowed {
		return false, ReasonAccessPathNeedsPermission
	}
	return true, ""
}
