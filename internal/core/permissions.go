package core

import (
	"fmt"
	"slices"
	"strings"
)

// Permission is one entry of the permission vocabulary (ADR-0014 section
// 1): "resource:action". Every API operation needs exactly one
// (x-ops-permission in api/openapi.yaml).
type Permission string

// PermissionsVersion is the version of the vocabulary. Entries are only
// ever appended; a rename keeps the old name for two versions.
const PermissionsVersion = 6

// The permission vocabulary.
const (
	PermUnitsRead       Permission = "units:read"
	PermLogsRead        Permission = "logs:read"
	PermUnitsControl    Permission = "units:control"
	PermUnitsStop       Permission = "units:stop"
	PermUnitsEdit       Permission = "units:edit"
	PermUnitsDelete     Permission = "units:delete"
	PermInboxManage     Permission = "inbox:manage"
	PermGroupsWrite     Permission = "groups:write"
	PermAccessPathClose Permission = "access_path:close"
	PermJobsRead        Permission = "jobs:read"
	PermBootsRead       Permission = "boots:read"
	PermAlertsRead      Permission = "alerts:read"
	PermAlertsAck       Permission = "alerts:ack"
	PermAlertsRules     Permission = "alerts:rules"
	PermAuditRead       Permission = "audit:read"
	// The forbidden zone: only user principals may ever do these.
	PermTokensManage     Permission = "tokens:manage"
	PermPolicyManage     Permission = "policy:manage"
	PermAutomationResume Permission = "automation:resume"
	// M5 (SPEC-0007, version 2): deciding approvals is in the forbidden
	// zone; pausing automation may be granted to anyone (pulling the
	// handbrake is always safe, releasing it is not).
	PermApprovalsDecide Permission = "approvals:decide"
	PermAutomationPause Permission = "automation:pause"
	// M5 batch 2: creating, changing and deleting AI agents (forbidden
	// zone: an agent can never manage agents, itself included).
	PermAgentsManage Permission = "agents:manage"
	// SPEC-0008 (version 4): reading the host's resources (CPU, memory,
	// GPU, disks, network, power).
	PermHostRead Permission = "host:read"
	// SPEC-0012 (version 5): defining what the panel executes (a process
	// unit's command, environment, working directory, runtime; a cmd
	// health check). Forbidden zone: managed processes run as the panel's
	// own system user, so whoever decides what runs owns the panel.
	PermUnitsExec Permission = "units:exec"
	// SPEC-0013 (version 6): where notifications go and what they link
	// to (notification channels, routes, public_url). Forbidden zone:
	// where data flows is for people to decide; alerts:rules only covers
	// the alert rules themselves.
	PermNotifyManage Permission = "notify:manage"
)

// PermNone marks the operations every authenticated principal may use on
// itself (and the public ones): health, login, logout, /auth/me, changing
// one's own password. It is not part of the vocabulary and can never be
// granted.
const PermNone Permission = "none"

// AllPermissions is the vocabulary in display order.
var AllPermissions = []Permission{
	PermUnitsRead, PermLogsRead, PermUnitsControl, PermUnitsStop, PermUnitsEdit, PermUnitsDelete,
	PermInboxManage, PermGroupsWrite, PermAccessPathClose, PermJobsRead, PermBootsRead,
	PermAlertsRead, PermAlertsAck, PermAlertsRules, PermAuditRead,
	PermTokensManage, PermPolicyManage, PermAutomationResume,
	PermApprovalsDecide, PermAutomationPause, PermAgentsManage, PermHostRead, PermUnitsExec, PermNotifyManage,
}

// ForbiddenZone lists the permissions no token, agent or system principal
// can hold; they cannot be granted (ADR-0014). The list is fixed in code:
// no configuration changes it.
var ForbiddenZone = []Permission{PermTokensManage, PermPolicyManage, PermAutomationResume, PermApprovalsDecide, PermAgentsManage, PermUnitsExec,
	PermNotifyManage}

// PermissionRisk is each permission's risk level.
var PermissionRisk = map[Permission]Risk{
	PermUnitsRead: RiskR0, PermLogsRead: RiskR0, PermUnitsControl: RiskR1, PermUnitsStop: RiskR2,
	PermUnitsEdit: RiskR3, PermUnitsDelete: RiskR3, PermInboxManage: RiskR3, PermGroupsWrite: RiskR2,
	PermAccessPathClose: RiskR3, PermJobsRead: RiskR0, PermBootsRead: RiskR0, PermAlertsRead: RiskR0,
	PermAlertsAck: RiskR1, PermAlertsRules: RiskR3, PermAuditRead: RiskR0,
	PermTokensManage: RiskForbidden, PermPolicyManage: RiskForbidden, PermAutomationResume: RiskForbidden,
	PermApprovalsDecide: RiskForbidden, PermAutomationPause: RiskR1, PermAgentsManage: RiskForbidden,
	PermHostRead: RiskR0, PermUnitsExec: RiskForbidden, PermNotifyManage: RiskForbidden,
}

// Change reports whether p changes something (risk R1 and above, the
// forbidden zone included): the automation switch, budgets, cooldowns,
// blast radius and require_plan only apply to changes.
func (p Permission) Change() bool {
	r, ok := PermissionRisk[p]
	return ok && r >= RiskR1
}

// Known reports whether p is in the vocabulary.
func (p Permission) Known() bool { return slices.Contains(AllPermissions, p) }

// Forbidden reports whether p is in the forbidden zone.
func (p Permission) Forbidden() bool { return slices.Contains(ForbiddenZone, p) }

// ActionPermission is the permission a job action needs.
func ActionPermission(a Action) Permission {
	switch a {
	case ActionStart, ActionRestart, ActionBootStart:
		return PermUnitsControl
	case ActionStop, ActionEnable, ActionDisable, ActionBootPush, ActionBootPull:
		return PermUnitsStop
	case ActionApply:
		return PermUnitsEdit
	case ActionDelete:
		return PermUnitsDelete
	case ActionAdopt, ActionIgnore, ActionUnignore:
		return PermInboxManage
	}
	return PermUnitsEdit
}

// RequestPermissions are the permissions a job request needs: its
// action's and, for a combined request, those of each part on its own
// (SPEC-0014 2.3). start with set_enabled needs what enable needs, stop
// with set_enabled what disable needs, an apply with restart_after what
// restart needs. effects are the further actions the request has the
// effect of in the units' current state (SPEC-0014 supplement: an apply
// that enables or starts a unit, a delete that stops it); each needs what
// it needs on its own. The action's own permission comes first; no
// repeats.
func RequestPermissions(req JobRequest, effects ...Action) []Permission {
	perms := []Permission{ActionPermission(req.Action)}
	add := func(a Action) {
		if p := ActionPermission(a); !slices.Contains(perms, p) {
			perms = append(perms, p)
		}
	}
	if req.SetEnabled != nil {
		if *req.SetEnabled {
			add(ActionEnable)
		} else {
			add(ActionDisable)
		}
	}
	if req.RestartAfter {
		add(ActionRestart)
	}
	for _, a := range effects {
		add(a)
	}
	return perms
}

// Resources is the resource scope of a statement: exactly one of all, a
// list of providers or a list of unit ids.
type Resources struct {
	All       bool     `json:"all,omitempty" yaml:"all,omitempty"`
	Providers []string `json:"providers,omitempty" yaml:"providers,omitempty"`
	Units     []string `json:"units,omitempty" yaml:"units,omitempty"`
}

// Covers reports whether id is inside the scope.
func (r Resources) Covers(id UnitID) bool {
	switch {
	case r.All:
		return true
	case len(r.Providers) > 0:
		return slices.Contains(r.Providers, id.Provider)
	default:
		return slices.Contains(r.Units, id.String())
	}
}

// ReadsEveryUnit reports whether statements let their holder read every
// unit: an allow statement grants units:read on all resources and no
// deny statement takes any of it back. A principal for whom this is false
// has a limited resource scope (SPEC-0013 B4): it sees no job outside it
// and no event that does not belong to a unit it may read.
func ReadsEveryUnit(stmts []Statement) bool {
	all := false
	for _, s := range stmts {
		if !slices.Contains(s.Permissions, PermUnitsRead) {
			continue
		}
		switch s.Effect {
		case EffectDeny:
			return false
		case EffectAllow:
			all = all || s.Resources.All
		}
	}
	return all
}

// CoversProvider reports whether every unit of a provider is inside the
// scope (for objects that are not units yet, such as discovered ones).
func (r Resources) CoversProvider(provider string) bool {
	return r.All || slices.Contains(r.Providers, provider)
}

// Statement grants (or denies) permissions on resources (ADR-0014 section
// 2): allow runs at once, require_approval waits for a user's approval,
// deny refuses. Conditions (SPEC-0007 3.1) restrict when an allow or
// require_approval statement applies; a deny statement has none.
type Statement struct {
	Permissions []Permission `json:"permissions"`
	Resources   Resources    `json:"resources"`
	Effect      Effect       `json:"effect"`
	Conditions  *Conditions  `json:"conditions,omitempty"`
}

// Validate checks a statement a token may hold.
func (s Statement) Validate() error {
	if len(s.Permissions) == 0 {
		return NewError(CodeInvalidArgument, "a statement needs at least one permission")
	}
	for _, p := range s.Permissions {
		switch {
		case !p.Known():
			return Errorf(CodeInvalidArgument, "unknown permission %q (vocabulary version %d)", p, PermissionsVersion).WithDetail("permission", string(p))
		case p.Forbidden():
			return Errorf(CodeInvalidArgument, "permission %q is in the forbidden zone and cannot be granted", p).WithDetail("permission", string(p))
		}
	}
	switch s.Effect {
	case EffectAllow, EffectRequireApproval:
	case EffectDeny:
		if !s.Conditions.IsZero() {
			return NewError(CodeInvalidArgument, "a deny statement takes no conditions: it always applies")
		}
	default:
		return Errorf(CodeInvalidArgument, "effect must be allow, require_approval or deny, not %q", s.Effect)
	}
	if err := s.Conditions.Validate(); err != nil {
		return err
	}
	n := 0
	if s.Resources.All {
		n++
	}
	if len(s.Resources.Providers) > 0 {
		n++
	}
	if len(s.Resources.Units) > 0 {
		n++
	}
	if n != 1 {
		return NewError(CodeInvalidArgument, "resources must be exactly one of all, providers or units")
	}
	for _, u := range s.Resources.Units {
		if _, err := ParseUnitID(u); err != nil {
			return Errorf(CodeInvalidArgument, "resources.units: %v", err)
		}
	}
	for _, p := range s.Resources.Providers {
		if strings.TrimSpace(p) == "" {
			return NewError(CodeInvalidArgument, "resources.providers: empty provider name")
		}
	}
	return nil
}

// Templates (ADR-0014 section 4): the starting points of a token and the
// targets of the migration of the old scopes.
const (
	TemplateRead    = "read"
	TemplateOperate = "operate"
	TemplateAdmin   = "admin"
	TemplateCustom  = "custom"
)

// host:read (SPEC-0008) is in both: viewers and operators see the
// resources page; stored grants made from the templates before it existed
// are widened at start-up (auth.MigrateHostRead).
var templatePerms = map[string][]Permission{
	TemplateRead: {PermUnitsRead, PermLogsRead, PermJobsRead, PermBootsRead, PermAlertsRead, PermAuditRead, PermHostRead},
	TemplateOperate: {PermUnitsRead, PermLogsRead, PermJobsRead, PermBootsRead, PermAlertsRead, PermAuditRead, PermHostRead,
		PermUnitsControl, PermUnitsStop, PermGroupsWrite, PermAlertsAck},
}

// TemplatePermissions lists a template's permissions (admin: the whole
// vocabulary outside the forbidden zone).
func TemplatePermissions(name string) ([]Permission, bool) {
	if name == TemplateAdmin {
		var out []Permission
		for _, p := range AllPermissions {
			if !p.Forbidden() {
				out = append(out, p)
			}
		}
		return out, true
	}
	p, ok := templatePerms[name]
	return append([]Permission(nil), p...), ok
}

// TemplateStatements is a template as statements on all resources.
func TemplateStatements(name string) []Statement {
	p, ok := TemplatePermissions(name)
	if !ok {
		return nil
	}
	return []Statement{{Permissions: p, Resources: Resources{All: true}, Effect: EffectAllow}}
}

// ScopeTemplate maps an old token scope (read, operate, admin) to its
// template; the highest scope wins.
func ScopeTemplate(scopes []Scope) string {
	switch {
	case slices.Contains(scopes, ScopeAdmin):
		return TemplateAdmin
	case slices.Contains(scopes, ScopeOperate):
		return TemplateOperate
	case slices.Contains(scopes, ScopeRead):
		return TemplateRead
	}
	return ""
}

// RoleStatements are the statements of a user role: admin holds every
// permission including the forbidden zone; operator and viewer hold the
// operate and read templates.
func RoleStatements(r Role) []Statement {
	switch r {
	case RoleAdmin:
		return []Statement{{Permissions: append([]Permission(nil), AllPermissions...), Resources: Resources{All: true}, Effect: EffectAllow}}
	case RoleOperator:
		return TemplateStatements(TemplateOperate)
	case RoleViewer:
		return TemplateStatements(TemplateRead)
	}
	return nil
}

// Grant is the outcome of checking statements for one permission and a
// set of targets.
type Grant struct {
	Allowed bool
	// Reason explains a refusal and names the target when there is one.
	Reason string
}

// CheckStatements applies statements to a request: an explicit deny wins
// over any allow; otherwise every target must be covered by an allow
// statement holding the permission (default deny). Without targets a
// statement holding the permission on any resource suffices (the caller
// filters or checks the concrete units).
func CheckStatements(stmts []Statement, perm Permission, targets []UnitID) Grant {
	for _, s := range stmts {
		if s.Effect != EffectDeny || !slices.Contains(s.Permissions, perm) {
			continue
		}
		if len(targets) == 0 && s.Resources.All {
			return Grant{Reason: fmt.Sprintf("%s is explicitly denied", perm)}
		}
		for _, t := range targets {
			if s.Resources.Covers(t) {
				return Grant{Reason: fmt.Sprintf("%s on %s is explicitly denied", perm, t)}
			}
		}
	}
	holds := false
	for _, s := range stmts {
		if s.Effect == EffectAllow && slices.Contains(s.Permissions, perm) {
			holds = true
		}
	}
	if !holds {
		return Grant{Reason: fmt.Sprintf("no statement grants %s", perm)}
	}
	for _, t := range targets {
		covered := false
		for _, s := range stmts {
			if s.Effect == EffectAllow && slices.Contains(s.Permissions, perm) && s.Resources.Covers(t) {
				covered = true
				break
			}
		}
		if !covered {
			return Grant{Reason: fmt.Sprintf("%s does not cover %s", perm, t)}
		}
	}
	return Grant{Allowed: true}
}

// EffectivePermissions is /auth/me's view of what a principal may do.
type EffectivePermissions struct {
	Version    int         `json:"version"`
	Statements []Statement `json:"statements"`
	// Channel is "local" for the local unix socket, "" otherwise.
	Channel string `json:"channel,omitempty"`
	// AccessPathLevel is the deployment's access path level for this
	// principal (A4); empty until then.
	AccessPathLevel string `json:"access_path_level,omitempty"`
	// Usage is the budget and cooldown state of the statements that have
	// max_per_hour or cooldown_per_unit (SPEC-0007 3.1).
	Usage []StatementUsage `json:"usage,omitempty"`
	// AutomationPaused: the automation switch is paused and applies to
	// this principal (its changes are refused).
	AutomationPaused bool `json:"automation_paused,omitempty"`
	// Chain and Bounds: a delegated or narrowed session's principal
	// chain and the statements its own are intersected with.
	Chain  []string `json:"chain,omitempty"`
	Bounds []Bound  `json:"bounds,omitempty"`
}
