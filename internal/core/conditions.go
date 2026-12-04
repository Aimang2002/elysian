package core

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// Conditions restrict when an allow or require_approval statement applies
// (ADR-0014 section 2, SPEC-0007 3.1). A statement whose conditions do not
// hold does not match; when no statement matches, the refusal names the
// condition (a Reason* code below). Budget, cooldown, blast radius and
// require_plan only speak about changes (Permission.Change); time_window
// and source_ips apply to every request.
type Conditions struct {
	// MaxPerHour is the budget: changes per principal and statement in a
	// sliding 60-minute window. Only executed changes count (dry runs and
	// refusals do not; a change waiting for approval counts when it is
	// submitted).
	MaxPerHour int `json:"max_per_hour,omitempty" yaml:"max_per_hour,omitempty"`
	// CooldownPerUnit is how long after a change of a unit the same
	// principal must wait before this statement allows another change of
	// that unit.
	CooldownPerUnit Duration `json:"cooldown_per_unit,omitempty" yaml:"cooldown_per_unit,omitempty"`
	// MaxUnitsPerJob is the blast radius: units one request touches,
	// after dependencies are expanded.
	MaxUnitsPerJob int `json:"max_units_per_job,omitempty" yaml:"max_units_per_job,omitempty"`
	// TimeWindow limits the statement to some hours, in the panel's time
	// zone; it may cross midnight.
	TimeWindow *TimeWindow `json:"time_window,omitempty" yaml:"time_window,omitempty"`
	// SourceIPs lists CIDRs (or addresses) the request must come from;
	// "local" stands for the local unix socket, which matches nothing
	// else.
	SourceIPs []string `json:"source_ips,omitempty" yaml:"source_ips,omitempty"`
	// RequirePlan makes an execution carry the plan_id of a dry run made
	// by the same principal within PlanTTL whose content is unchanged.
	RequirePlan bool `json:"require_plan,omitempty" yaml:"require_plan,omitempty"`
}

// TimeWindow is {days: [mon..sun], from: "23:00", to: "08:00"}. Days are
// the days the window starts on (empty: every day). from == to is refused.
type TimeWindow struct {
	Days []string `json:"days,omitempty" yaml:"days,omitempty"`
	From string   `json:"from" yaml:"from"`
	To   string   `json:"to" yaml:"to"`
}

// PlanTTL is how long a dry run's plan_id stays valid (SPEC-0007 3.1).
const PlanTTL = 10 * time.Minute

// SourceLocal is the source of requests over the local unix socket.
const SourceLocal = "local"

// Stable reason codes of policy refusals (Decision.ReasonCode). They are
// part of the API contract.
const (
	ReasonForbiddenZone = "forbidden_zone"
	// ReasonExecHumanOnly: the change touches execution fields (what the
	// panel runs and how, SPEC-0012), which only a person may define.
	ReasonExecHumanOnly     = "exec_human_only"
	ReasonBudgetExhausted   = "budget_exhausted"
	ReasonCooldown          = "cooldown"
	ReasonBlastRadius       = "blast_radius"
	ReasonOutsideTimeWindow = "outside_time_window"
	ReasonSourceIP          = "source_ip"
	ReasonPlanRequired      = "plan_required"
	ReasonPlanStale         = "plan_stale"
	ReasonAutomationPaused  = "automation_paused"
	// ReasonApprovalNotSupported: a require_approval statement matched an
	// operation that is not a job (groups, alert rules, notification
	// settings): there is nothing to approve, so it is refused.
	ReasonApprovalNotSupported = "approval_not_supported"
	// Outcomes of approval tickets recorded on their jobs.
	ReasonApprovalRejected = "approval_rejected"
	ReasonApprovalExpired  = "approval_expired"
	// ReasonRequesterGone: when the ticket was approved, its requester no
	// longer existed (deleted, disabled) or its credential was revoked or
	// had expired (SPEC-0014 2.2).
	ReasonRequesterGone = "requester_gone"
	// ReasonRequesterNarrowed: when the ticket was approved, its
	// requester's current statements no longer allowed the change.
	ReasonRequesterNarrowed = "requester_narrowed"
)

var weekdays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// IsZero reports whether no condition is set (nil included).
func (c *Conditions) IsZero() bool {
	return c == nil || (c.MaxPerHour == 0 && c.CooldownPerUnit == 0 && c.MaxUnitsPerJob == 0 && c.TimeWindow == nil &&
		len(c.SourceIPs) == 0 && !c.RequirePlan)
}

// Validate checks the conditions (nil is valid).
func (c *Conditions) Validate() error {
	if c == nil {
		return nil
	}
	bad := func(format string, args ...any) error {
		return Errorf(CodeInvalidArgument, "conditions."+format, args...)
	}
	if c.MaxPerHour < 0 || c.MaxPerHour > 10000 {
		return bad("max_per_hour must be between 1 and 10000")
	}
	if d := c.CooldownPerUnit.D(); d < 0 || d > 24*time.Hour {
		return bad("cooldown_per_unit must be between 1s and 24h")
	}
	if c.MaxUnitsPerJob < 0 || c.MaxUnitsPerJob > 10000 {
		return bad("max_units_per_job must be between 1 and 10000")
	}
	if w := c.TimeWindow; w != nil {
		if _, _, err := w.minutes(); err != nil {
			return bad("time_window: %v", err)
		}
		for _, d := range w.Days {
			if !slices.Contains(weekdays, strings.ToLower(d)) {
				return bad("time_window.days: %q is not one of mon, tue, wed, thu, fri, sat, sun", d)
			}
		}
	}
	for _, s := range c.SourceIPs {
		if s == SourceLocal {
			continue
		}
		if _, err := ParseSource(s); err != nil {
			return bad("source_ips: %v", err)
		}
	}
	return nil
}

// ParseSource parses one source_ips entry (an address or a CIDR).
func ParseSource(s string) (netip.Prefix, error) {
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%q is neither an address, a CIDR nor local", s)
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// SourceMatches reports whether a request source (an address, or "local")
// is in the list.
func SourceMatches(list []string, source string) bool {
	if source == SourceLocal {
		return slices.Contains(list, SourceLocal)
	}
	a, err := netip.ParseAddr(source)
	if err != nil {
		return false
	}
	a = a.Unmap()
	for _, s := range list {
		if s == SourceLocal {
			continue
		}
		if p, err := ParseSource(s); err == nil && p.Contains(a) {
			return true
		}
	}
	return false
}

func (w TimeWindow) minutes() (from, to int, err error) {
	p := func(s string) (int, error) {
		t, err := time.Parse("15:04", s)
		if err != nil {
			return 0, fmt.Errorf("%q is not HH:MM", s)
		}
		return t.Hour()*60 + t.Minute(), nil
	}
	if from, err = p(w.From); err != nil {
		return 0, 0, err
	}
	if to, err = p(w.To); err != nil {
		return 0, 0, err
	}
	if from == to {
		return 0, 0, fmt.Errorf("from and to must differ")
	}
	return from, to, nil
}

// Contains reports whether t (already in the panel's time zone) is inside
// the window. A window crossing midnight belongs to the day it starts on:
// {days: [fri], from: 23:00, to: 08:00} covers Friday 23:00 to Saturday
// 08:00.
func (w TimeWindow) Contains(t time.Time) bool {
	from, to, err := w.minutes()
	if err != nil {
		return false
	}
	m := t.Hour()*60 + t.Minute()
	day := func(d time.Time) bool {
		if len(w.Days) == 0 {
			return true
		}
		name := weekdays[d.Weekday()]
		for _, x := range w.Days {
			if strings.ToLower(x) == name {
				return true
			}
		}
		return false
	}
	if from < to {
		return m >= from && m < to && day(t)
	}
	// Crossing midnight: the evening part belongs to today, the morning
	// part to yesterday.
	if m >= from {
		return day(t)
	}
	if m < to {
		return day(t.AddDate(0, 0, -1))
	}
	return false
}
