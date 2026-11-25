package core

import "context"

// KindGroup is the kind of group documents.
const KindGroup = "Group"

// Group is a declarative group definition (groups.d/<name>.yaml). Units
// reference groups by name in metadata.group; a name nobody defines is
// still a valid group (shown by name, after the defined ones).
type Group struct {
	APIVersion string    `yaml:"apiVersion" json:"apiVersion"`
	Kind       string    `yaml:"kind" json:"kind"`
	Metadata   GroupMeta `yaml:"metadata" json:"metadata"`
	Spec       GroupSpec `yaml:"spec" json:"spec"`
}

// GroupMeta names a group.
type GroupMeta struct {
	Name  string `yaml:"name" json:"name"`
	Title string `yaml:"title,omitempty" json:"title,omitempty"`
}

// GroupSpec holds a group's display settings.
type GroupSpec struct {
	// Order sorts groups (smaller first, then by name).
	Order       int    `yaml:"order,omitempty" json:"order,omitempty"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
}

// GroupStore persists group definitions. Deleting a group never touches
// a unit.
type GroupStore interface {
	// ListGroups returns the valid definitions and the files that could
	// not be loaded.
	ListGroups(ctx context.Context) ([]Group, []SpecProblem, error)
	// PutGroup validates, fills in apiVersion and kind, and stores g.
	PutGroup(ctx context.Context, g Group) (Group, error)
	// DeleteGroup removes a definition (not_found when there is none).
	DeleteGroup(ctx context.Context, name string) error
}

// ValidateGroup checks a group document. Field paths are from the
// document root.
func ValidateGroup(g Group) error {
	v := &ValidationError{}
	if g.APIVersion != "" && g.APIVersion != APIVersion {
		v.AddC("apiVersion", FieldConst, P("value", APIVersion), "must be %q", APIVersion)
	}
	if g.Kind != "" && g.Kind != KindGroup {
		v.AddC("kind", FieldConst, P("value", KindGroup), "must be %q", KindGroup)
	}
	if g.Metadata.Name == "" {
		v.AddC("metadata.name", FieldRequired, nil, "required")
	} else if err := ValidateUnitName(g.Metadata.Name); err != nil {
		v.AddC("metadata.name", FieldInvalidName, P("value", g.Metadata.Name), "%s", AsError(err).Message)
	}
	if g.Spec.Order < 0 || g.Spec.Order > 1_000_000 {
		v.AddC("spec.order", FieldRange, P("min", "0", "max", "1000000"), "must be between 0 and 1000000")
	}
	if len(g.Metadata.Title) > 200 {
		v.AddC("metadata.title", FieldRange, P("min", "0", "max", "200"), "at most 200 characters")
	}
	if len(g.Spec.Description) > 2000 {
		v.AddC("spec.description", FieldRange, P("min", "0", "max", "2000"), "at most 2000 characters")
	}
	return v.Err()
}
