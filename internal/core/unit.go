package core

import (
	"encoding/json"
	"fmt"
	"time"
)

// Spec document constants.
const (
	APIVersion = "ops/v1"
	KindUnit   = "Unit"
)

// Dependency conditions for depends_on.
const (
	ConditionStarted = "started"
	ConditionHealthy = "healthy"
)

// Actions taken by the reconciler when a unit becomes unhealthy.
const (
	OnUnhealthyNone    = "none"
	OnUnhealthyRestart = "restart"
	OnUnhealthyNotify  = "notify"
)

// Unit is one declarative unit document from units.d/*.yaml (the desired
// state). It is the single source of truth for a unit's definition.
type Unit struct {
	APIVersion string   `yaml:"apiVersion" json:"apiVersion"`
	Kind       string   `yaml:"kind" json:"kind"`
	Metadata   Metadata `yaml:"metadata" json:"metadata"`
	Spec       Spec     `yaml:"spec" json:"spec"`
}

// Metadata names and classifies a unit.
type Metadata struct {
	Name  string   `yaml:"name" json:"name"`
	Title string   `yaml:"title,omitempty" json:"title,omitempty"`
	Group string   `yaml:"group,omitempty" json:"group,omitempty"`
	Tags  []string `yaml:"tags,omitempty" json:"tags,omitempty"`
}

// Spec holds the provider-independent fields of a unit plus the
// provider-specific sections (for example "process" or "ref"), which are
// kept verbatim in Config and interpreted only by the provider.
type Spec struct {
	Provider  string `yaml:"provider" json:"provider"`
	Enabled   bool   `yaml:"enabled" json:"enabled"`
	Protected bool   `yaml:"protected,omitempty" json:"protected,omitempty"`
	// AccessPath marks the unit as the deployment's access path (frpc,
	// ADR-0013): it implies protected, and whether it may be closed
	// remotely depends on policy.access_path. Only an admin user session
	// or the local channel may set it.
	AccessPath bool `yaml:"access_path,omitempty" json:"access_path,omitempty"`
	// AccessCheck is the optional local HTTP probe that decides whether an
	// access path unit has recovered after a restart.
	AccessCheck *AccessCheck `yaml:"access_check,omitempty" json:"access_check,omitempty"`
	// AutoRepair overrides the provider default for automatic repair of a
	// drifted unit (process: on; docker/systemd: off).
	AutoRepair *bool          `yaml:"auto_repair,omitempty" json:"auto_repair,omitempty"`
	DependsOn  []Dependency   `yaml:"depends_on,omitempty" json:"depends_on,omitempty"`
	Health     *HealthSpec    `yaml:"health,omitempty" json:"health,omitempty"`
	Notify     map[string]any `yaml:"notify,omitempty" json:"notify,omitempty"`
	Links      []Link         `yaml:"links,omitempty" json:"links,omitempty"`
	Config     map[string]any `yaml:",inline" json:"-"`
}

// MarshalJSON flattens Config into the spec object, mirroring the YAML form.
func (s Spec) MarshalJSON() ([]byte, error) {
	type plain Spec
	b, err := json.Marshal(plain(s))
	if err != nil {
		return nil, fmt.Errorf("marshal spec: %w", err)
	}
	if len(s.Config) == 0 {
		return b, nil
	}
	m := map[string]any{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("marshal spec: %w", err)
	}
	for k, v := range s.Config {
		if _, taken := m[k]; !taken {
			m[k] = v
		}
	}
	return json.Marshal(m)
}

// Dependency is one depends_on entry. Unit is a unit name or a full UnitID.
type Dependency struct {
	Unit      string `yaml:"unit" json:"unit"`
	Condition string `yaml:"condition,omitempty" json:"condition,omitempty"`
}

// EffectiveCondition returns the condition with its default applied.
func (d Dependency) EffectiveCondition() string {
	if d.Condition == "" {
		return ConditionStarted
	}
	return d.Condition
}

// Link is a related URL shown on the unit page.
type Link struct {
	Title string `yaml:"title,omitempty" json:"title,omitempty"`
	URL   string `yaml:"url" json:"url"`
}

// HealthSpec configures the health check of a unit. Type selects a Probe
// implementation; the probe-specific keys (url, port, command, ...) stay in
// Config.
type HealthSpec struct {
	Type        string         `yaml:"type" json:"type"`
	Interval    Duration       `yaml:"interval,omitempty" json:"interval,omitempty"`
	Timeout     Duration       `yaml:"timeout,omitempty" json:"timeout,omitempty"`
	Failures    int            `yaml:"failures,omitempty" json:"failures,omitempty"`
	StartPeriod Duration       `yaml:"start_period,omitempty" json:"start_period,omitempty"`
	OnUnhealthy string         `yaml:"on_unhealthy,omitempty" json:"on_unhealthy,omitempty"`
	Config      map[string]any `yaml:",inline" json:"-"`
}

// Health check defaults.
const (
	DefaultHealthInterval = 15 * time.Second
	DefaultHealthTimeout  = 3 * time.Second
	DefaultHealthFailures = 3
)

// EffectiveInterval returns the interval with its default applied.
func (h HealthSpec) EffectiveInterval() time.Duration {
	if h.Interval <= 0 {
		return DefaultHealthInterval
	}
	return h.Interval.D()
}

// EffectiveTimeout returns the timeout with its default applied.
func (h HealthSpec) EffectiveTimeout() time.Duration {
	if h.Timeout <= 0 {
		return DefaultHealthTimeout
	}
	return h.Timeout.D()
}

// EffectiveFailures returns the failure threshold with its default applied.
func (h HealthSpec) EffectiveFailures() int {
	if h.Failures <= 0 {
		return DefaultHealthFailures
	}
	return h.Failures
}

// EffectiveOnUnhealthy returns on_unhealthy with its default applied.
func (h HealthSpec) EffectiveOnUnhealthy() string {
	if h.OnUnhealthy == "" {
		return OnUnhealthyNone
	}
	return h.OnUnhealthy
}

// MarshalJSON flattens Config into the health object.
func (h HealthSpec) MarshalJSON() ([]byte, error) {
	type plain HealthSpec
	b, err := json.Marshal(plain(h))
	if err != nil {
		return nil, fmt.Errorf("marshal health: %w", err)
	}
	if len(h.Config) == 0 {
		return b, nil
	}
	m := map[string]any{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("marshal health: %w", err)
	}
	for k, v := range h.Config {
		if _, taken := m[k]; !taken {
			m[k] = v
		}
	}
	return json.Marshal(m)
}

// ID returns the unit id on the given node.
func (u Unit) ID(node string) UnitID {
	return UnitID{Node: node, Provider: u.Spec.Provider, Name: u.Metadata.Name}
}

// DisplayTitle returns the title, falling back to the name.
func (u Unit) DisplayTitle() string {
	if u.Metadata.Title != "" {
		return u.Metadata.Title
	}
	return u.Metadata.Name
}

// Raw returns the provider's view of the spec.
func (u Unit) Raw(node string) RawSpec {
	return RawSpec{ID: u.ID(node), Config: u.Spec.Config}
}

// Ref returns the reference passed to provider calls.
func (u Unit) Ref(node string) Ref {
	return Ref{ID: u.ID(node), Spec: u.Raw(node)}
}

// Duration is a time.Duration written as a Go duration string ("3s", "1m")
// in YAML and JSON.
type Duration time.Duration

// D returns the value as a time.Duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

// String implements fmt.Stringer.
func (d Duration) String() string { return time.Duration(d).String() }

// MarshalText implements encoding.TextMarshaler.
func (d Duration) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

// UnmarshalText implements encoding.TextUnmarshaler.
func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return fmt.Errorf("invalid duration %q: use a value like 500ms, 3s or 1m", string(b))
	}
	if v < 0 {
		return fmt.Errorf("invalid duration %q: must not be negative", string(b))
	}
	*d = Duration(v)
	return nil
}
