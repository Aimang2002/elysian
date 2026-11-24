package core

import (
	"fmt"
	"regexp"
	"strings"
)

// LocalNode is the node name of the machine the manager runs on.
const LocalNode = "local"

var (
	nameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)
	segmentRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
)

// UnitID identifies a unit globally as <node>/<provider>/<name>. It is URL
// safe and immutable once the unit is created.
type UnitID struct {
	Node     string
	Provider string
	Name     string
}

// NewUnitID builds and validates a UnitID.
func NewUnitID(node, provider, name string) (UnitID, error) {
	id := UnitID{Node: node, Provider: provider, Name: name}
	return id, id.Validate()
}

// ParseUnitID parses "<node>/<provider>/<name>".
func ParseUnitID(s string) (UnitID, error) {
	parts := strings.Split(s, "/")
	if len(parts) != 3 {
		return UnitID{}, Errorf(CodeInvalidArgument, "unit id %q: want <node>/<provider>/<name>", s)
	}
	return NewUnitID(parts[0], parts[1], parts[2])
}

// ValidateUnitName reports whether name is a valid unit name: lower-case
// letters, digits, '.', '_' and '-', starting with a letter or digit, at most
// 63 characters.
func ValidateUnitName(name string) error {
	if !nameRe.MatchString(name) {
		return Errorf(CodeInvalidArgument, "invalid unit name %q: use lower-case letters, digits, '.', '_' or '-', start with a letter or digit, at most 63 characters", name)
	}
	return nil
}

// Validate checks every segment of the id.
func (id UnitID) Validate() error {
	if !segmentRe.MatchString(id.Node) {
		return Errorf(CodeInvalidArgument, "invalid node %q in unit id", id.Node)
	}
	if !segmentRe.MatchString(id.Provider) {
		return Errorf(CodeInvalidArgument, "invalid provider %q in unit id", id.Provider)
	}
	return ValidateUnitName(id.Name)
}

// IsZero reports whether the id is unset.
func (id UnitID) IsZero() bool { return id == UnitID{} }

// String formats the id as <node>/<provider>/<name>.
func (id UnitID) String() string {
	if id.IsZero() {
		return ""
	}
	return id.Node + "/" + id.Provider + "/" + id.Name
}

// MarshalText implements encoding.TextMarshaler.
func (id UnitID) MarshalText() ([]byte, error) { return []byte(id.String()), nil }

// UnmarshalText implements encoding.TextUnmarshaler.
func (id *UnitID) UnmarshalText(b []byte) error {
	if len(b) == 0 {
		*id = UnitID{}
		return nil
	}
	parsed, err := ParseUnitID(string(b))
	if err != nil {
		return fmt.Errorf("unmarshal unit id: %w", err)
	}
	*id = parsed
	return nil
}
