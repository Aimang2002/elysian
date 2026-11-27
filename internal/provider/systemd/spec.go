package systemd

import (
	"regexp"
	"strings"

	"github.com/Aimang2002/operations/internal/core"
)

// Scopes of a systemd unit: the user manager (the panel's own user, over
// the user bus) or the system manager (over the system bus, read-only).
const (
	ScopeUser   = "user"
	ScopeSystem = "system"
)

// unitRef names one unit of one manager.
type unitRef struct {
	Scope string
	Unit  string
}

func (u unitRef) String() string { return u.Scope + "/" + u.Unit }

// unitNameRe is the subset of systemd unit names the provider accepts: the
// characters systemd allows in a name, an optional instance and the
// .service suffix. The name reaches journalctl as an argument (never a
// shell), and a leading "-" is refused so it can never look like an option.
var unitNameRe = regexp.MustCompile(`^[a-zA-Z0-9:_.\\][a-zA-Z0-9:_.\\-]*(@[a-zA-Z0-9:_.\\-]*)?\.service$`)

// maxUnitName is systemd's limit (UNIT_NAME_MAX).
const maxUnitName = 255

// isTemplate reports a template unit (foo@.service): it has no instance
// and cannot run by itself.
func isTemplate(name string) bool { return strings.HasSuffix(name, "@.service") }

// validUnitName reports whether name is an acceptable service unit name.
func validUnitName(name string) bool {
	return len(name) <= maxUnitName && unitNameRe.MatchString(name)
}

// refOf reads spec.systemd. It does not validate.
func refOf(raw core.RawSpec) unitRef {
	m, _ := raw.Config[Kind].(map[string]any)
	scope, _ := m["scope"].(string)
	unit, _ := m["unit"].(string)
	return unitRef{Scope: scope, Unit: unit}
}

// validate checks the systemd section. self is the manager's own unit
// (zero when it does not run inside a service unit).
func validate(raw core.RawSpec, self unitRef) error {
	v := &core.ValidationError{}
	known := append(core.GenericSpecKeys(), Kind)
	for k := range raw.Config {
		if k != Kind {
			v.AddUnknown(k, k, known)
		}
	}
	sec, ok := raw.Config[Kind]
	if !ok {
		v.AddC(Kind, core.FieldRequired, nil, "required: the systemd section names the unit")
		return v.Err()
	}
	m, ok := sec.(map[string]any)
	if !ok {
		v.AddC(Kind, core.FieldType, core.P("expected", "mapping"), "must be a mapping")
		return v.Err()
	}
	for k := range m {
		if k != "scope" && k != "unit" {
			v.AddUnknown(Kind+"."+k, k, []string{"scope", "unit"})
		}
	}
	scope, scopeStr := m["scope"].(string)
	switch {
	case m["scope"] == nil:
		v.AddC(Kind+".scope", core.FieldRequired, core.P("example", ScopeUser), "required: user or system")
	case !scopeStr:
		v.AddC(Kind+".scope", core.FieldType, core.P("expected", "string"), "must be a string")
	case scope != ScopeUser && scope != ScopeSystem:
		v.AddC(Kind+".scope", core.FieldOneOf, core.P("values", ScopeUser+","+ScopeSystem), "must be user or system")
	}
	unit, unitStr := m["unit"].(string)
	switch {
	case m["unit"] == nil:
		v.AddC(Kind+".unit", core.FieldRequired, core.P("example", "bticket-monitor.service"), "required: the unit name, ending in .service")
	case !unitStr:
		v.AddC(Kind+".unit", core.FieldType, core.P("expected", "string"), "must be a string")
	case isTemplate(unit):
		v.AddC(Kind+".unit", core.FieldTemplateUnit, core.P("value", unit), "%s is a template unit; name an instance (foo@bar.service) instead", unit)
	case !validUnitName(unit):
		v.AddC(Kind+".unit", core.FieldInvalidName, core.P("value", unit), "not a valid service unit name (it must end in .service)")
	case self.Unit != "" && scope == self.Scope && unit == self.Unit:
		v.AddC(Kind+".unit", core.FieldSelfUnit, core.P("value", unit), "%s is the unit the panel itself runs in; the panel cannot manage itself", unit)
	}
	return v.Err()
}

// parseSelfUnit finds the unit a process runs in from the content of
// /proc/<pid>/cgroup (cgroup v2: "0::/path"). The unit is the innermost
// .service component of the path; it belongs to the user manager when an
// outer component is user@UID.service. ok is false for processes outside
// any service (a login session, for example).
func parseSelfUnit(content string) (unitRef, bool) {
	path := ""
	for _, line := range strings.Split(content, "\n") {
		if p, found := strings.CutPrefix(strings.TrimSpace(line), "0::"); found {
			path = p
			break
		}
	}
	if path == "" {
		return unitRef{}, false
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i := len(parts) - 1; i >= 0; i-- {
		if !strings.HasSuffix(parts[i], ".service") {
			continue
		}
		for j := 0; j < i; j++ {
			if strings.HasPrefix(parts[j], "user@") && strings.HasSuffix(parts[j], ".service") {
				return unitRef{Scope: ScopeUser, Unit: parts[i]}, true
			}
		}
		return unitRef{Scope: ScopeSystem, Unit: parts[i]}, true
	}
	return unitRef{}, false
}

// suggestName turns a unit name into a default panel unit name: without
// .service, lower case, with characters the panel does not allow replaced.
func suggestName(unit string) string {
	base := strings.ToLower(strings.TrimSuffix(unit, ".service"))
	var b strings.Builder
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	return strings.Trim(b.String(), "-._")
}
