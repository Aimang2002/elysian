package core

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"time"
)

// RawSpec is a provider's view of a unit spec: the unit id plus the
// provider-specific sections of spec (for example the "process" mapping).
// Values are YAML-decoded generic data (maps, slices, strings, numbers).
type RawSpec struct {
	ID     UnitID
	Config map[string]any
}

// Ref identifies the unit a provider call is about and carries the spec the
// call must act on.
type Ref struct {
	ID   UnitID
	Spec RawSpec
}

// JSONSchema is a JSON Schema document describing a provider's spec section.
// The UI renders create/edit forms from it.
type JSONSchema = json.RawMessage

// StartOptions carries per-call information for Provider.Start.
type StartOptions struct {
	// Reason is the human or system reason recorded with the start.
	Reason string
}

// StopOptions carries per-call information for Provider.Stop.
type StopOptions struct {
	Reason string
	// Timeout overrides the spec's grace period before a forced kill when
	// greater than zero.
	Timeout time.Duration
}

// Provider is the driver of one unit source (process, docker, systemd, ...).
//
// Contract for implementers:
//   - Kind returns the stable provider name used in specs and unit ids.
//   - Validate must reject every spec Start could not act on and return a
//     *ValidationError whose field paths are relative to "spec" (for
//     example "process.command"). It must not touch the system.
//   - Observe returns the current state without changing anything.
//   - Start and Stop are idempotent: starting a running unit or stopping a
//     stopped unit succeeds without side effects. They return once the
//     action has been initiated or completed; callers learn the outcome
//     from Observe or Watcher.
//   - Every call honours ctx cancellation. A failure of the provider must
//     only affect its own units; the core marks them unknown.
//   - The manager exiting must never stop the units a provider manages
//     (ADR-0006).
//   - Only the job engine calls Start/Stop/Restart; nothing else may.
type Provider interface {
	Kind() string
	Validate(spec RawSpec) error
	Schema() JSONSchema
	Observe(ctx context.Context, ref Ref) (Observation, error)
	Start(ctx context.Context, ref Ref, opt StartOptions) error
	Stop(ctx context.Context, ref Ref, opt StopOptions) error
}

// Watcher is implemented by providers that push observations. Watch blocks
// until ctx is done, sending every state change of any of its units to sink.
// Sends must respect ctx so that Watch returns promptly on cancellation.
type Watcher interface {
	Watch(ctx context.Context, sink chan<- Observation) error
}

// Adopter is implemented by providers that keep instances alive across
// manager restarts. Adopt is called once per unit when the manager starts
// (or when the unit first appears) before any Start; it re-attaches to an
// instance that survived the restart and resumes supervising it. It must
// never start or stop anything except as the unit's own restart policy
// dictates for an instance found dead.
type Adopter interface {
	Adopt(ctx context.Context, ref Ref) (Observation, error)
}

// Forgetter is implemented by providers that hold per-unit state. Forget is
// called after a unit was removed from the spec set; the provider drops its
// supervision state without stopping anything.
type Forgetter interface {
	Forget(ctx context.Context, id UnitID)
}

// Discovered is an object found by a Discoverer. The discovery service
// leaves out the managed and ignored ones (overview 3.2).
type Discovered struct {
	Provider string `json:"provider"`
	// Name is the provider's own name of the object (docker: the
	// container name, case preserved).
	Name  string `json:"name"`
	Title string `json:"title,omitempty"`
	// Ref is what a unit stores in its provider section to reference the
	// object (docker: {"container": name}); a unit with the same provider
	// and the same values manages the object.
	Ref   map[string]any `json:"ref"`
	Phase Phase          `json:"phase"`
	// Suggested is the spec fragment to adopt the object with: the
	// provider section and "enabled" derived from the object's own boot
	// setting (docker: restart policy, spec A6).
	Suggested map[string]any `json:"suggested"`
	// SuggestedName is the default unit name (the object name in lower
	// case); it may be invalid, which adopting reports as a field error.
	SuggestedName string `json:"suggested_name"`
	// Attributes are display-only facts from the same whitelist as
	// Observation.Attributes (never environment, command line or mounts).
	Attributes map[string]string `json:"attributes"`
}

// Discoverer is implemented by providers whose objects exist independently
// (docker, systemd). Discover lists them; it must not change anything.
// When the provider cannot be asked it returns an error, preferably a
// *ReasonError with the same reason code unit status would carry.
type Discoverer interface {
	Discover(ctx context.Context) ([]Discovered, error)
}

// DiscoveryNotifier is implemented by discoverers that know when their
// set of objects may have changed (an object created, removed, renamed or
// changing state; the provider becoming reachable or unreachable). The
// channel is signalled without blocking; the discovery service also
// rediscovers on a timer.
type DiscoveryNotifier interface {
	DiscoveryChanges() <-chan struct{}
}

// ReasonError is an error with a stable reason code and params, for
// clients to localise (for example docker_unavailable with a cause).
type ReasonError struct {
	Code   string
	Params map[string]string
	Err    error
}

func (e *ReasonError) Error() string { return e.Err.Error() }
func (e *ReasonError) Unwrap() error { return e.Err }

// ObjectRef names an object of a provider that is not (or not yet) a
// unit, for example a discovered container.
type ObjectRef struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
}

// String formats the reference as provider/name.
func (o ObjectRef) String() string { return o.Provider + "/" + o.Name }

// Logger is implemented by providers that can serve unit logs.
type Logger interface {
	Logs(ctx context.Context, ref Ref, q LogQuery) (LogStream, error)
}

// Stats is a resource usage sample of a unit (summed over its processes).
type Stats struct {
	Time time.Time `json:"time"`
	// CPUSeconds is the cumulative CPU time (user+system).
	CPUSeconds float64 `json:"cpu_seconds"`
	// CPUPercent is the usage since the previous sample, 100 = one core.
	CPUPercent float64 `json:"cpu_percent"`
	RSSBytes   uint64  `json:"rss_bytes"`
	Processes  int     `json:"processes"`
}

// Statser is implemented by providers that can sample resource usage.
type Statser interface {
	Stats(ctx context.Context, ref Ref) (Stats, error)
}

// Display is how clients present a provider's units: the board header on the
// overview and the source column elsewhere (docs/architecture/ui-design.md).
type Display struct {
	// Code is a short upper-case code shown in monospace (at most 6
	// characters): DOCKER, PROC, SYSD.
	Code string `json:"code"`
	// Title is the board title, already in the interface language.
	Title string `json:"title"`
	// Icon names an icon in the client's icon table; clients fall back to
	// a generic icon for names they do not know, including "".
	Icon string `json:"icon"`
	// Order sorts boards; smaller comes first.
	Order int `json:"order"`
}

// DisplayDefaultOrder is the order of providers that declare no display:
// after every provider that does.
const DisplayDefaultOrder = 1000

// Displayer is implemented by providers that declare how their units are
// shown. Implementations must return the same value on every call. Clients
// render a board for every provider from this alone, so a new provider
// needs no client change.
type Displayer interface {
	Display() Display
}

// DisplayOf returns a provider's display information: what it declares, or
// its kind in upper case (at most 6 characters) as code and title with an
// empty icon and DisplayDefaultOrder.
func DisplayOf(p Provider) Display {
	if d, ok := p.(Displayer); ok {
		return d.Display()
	}
	code := strings.ToUpper(p.Kind())
	if r := []rune(code); len(r) > 6 {
		code = string(r[:6])
	}
	return Display{Code: code, Title: p.Kind(), Order: DisplayDefaultOrder}
}

// Restarter is implemented by providers with a native restart. Without it
// the core restarts by Stop followed by Start.
type Restarter interface {
	Restart(ctx context.Context, ref Ref) error
}

// BootToggler is implemented by providers that mirror "enabled" into the
// external system's own boot setting (systemd enable, docker restart
// policy).
type BootToggler interface {
	SetBoot(ctx context.Context, ref Ref, on bool) error
}

// ExecSession is an interactive exec session (reserved for the web terminal).
type ExecSession interface {
	io.ReadWriteCloser
}

// Execer is reserved for the web terminal.
type Execer interface {
	Exec(ctx context.Context, ref Ref, cmd []string) (ExecSession, error)
}

// ProviderDefaults are provider-wide defaults for generic spec fields.
type ProviderDefaults struct {
	// AutoRepair is the default of spec.auto_repair.
	AutoRepair bool
}

// Defaulter is implemented by providers that want non-zero defaults. A
// provider without it gets the zero ProviderDefaults (no auto repair).
type Defaulter interface {
	Defaults() ProviderDefaults
}

// CapabilityLimiter is implemented by providers that cannot offer every
// capability for every unit (for example read-only system units).
type CapabilityLimiter interface {
	DeniedCapabilities(ref Ref) []Capability
}

// DeletePolicy is implemented by providers whose units outlive the panel's
// configuration (docker): StopsBeforeDelete false means deleting a unit
// only removes its spec and never stops anything. Providers without it are
// stopped before their spec is deleted.
type DeletePolicy interface {
	StopsBeforeDelete() bool
}

// StopsBeforeDelete reports a provider's delete semantics.
func StopsBeforeDelete(p Provider) bool {
	if d, ok := p.(DeletePolicy); ok {
		return d.StopsBeforeDelete()
	}
	return true
}
