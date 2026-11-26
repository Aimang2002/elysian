package core

import "context"

// Template is a starting point for a new unit offered by a provider. Unit
// is a partial unit document (generic data as decoded from JSON/YAML).
type Template struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	// Unit pre-fills the form. Only meaningful values belong here
	// (structure, runtime type), never dummy paths or commands.
	Unit map[string]any `json:"unit"`
	// Placeholders are example values shown as input hints, keyed by
	// dotted field path; a list item is addressed by index
	// ("spec.process.command.0").
	Placeholders map[string]string `json:"placeholders,omitempty"`
}

// Templater is implemented by providers that offer templates for the
// create form. Titles and descriptions are shown as given.
type Templater interface {
	Templates() []Template
}

// PreflightIssue is a warning found while checking a change. Code is
// stable; Params carry values for the message.
type PreflightIssue struct {
	Code    string            `json:"code"`
	Field   string            `json:"field,omitempty"`
	Message string            `json:"message"`
	Params  map[string]string `json:"params,omitempty"`
}

// PreflightEffect states what saving a change will do.
type PreflightEffect struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Params  map[string]string `json:"params,omitempty"`
}

// Preflight is the result of checking a change before it is made.
type Preflight struct {
	Warnings []PreflightIssue  `json:"warnings"`
	Effects  []PreflightEffect `json:"effects"`
}

// Preflight warning codes.
const (
	WarnExecutableMissing      = "executable_missing"
	WarnNotExecutable          = "not_executable"
	WarnCwdMissing             = "cwd_missing"
	WarnVenvMissing            = "venv_missing"
	WarnVenvInterpreterMissing = "venv_interpreter_missing"
	WarnEnvFileMissing         = "env_file_missing"
)

// Preflight effect codes.
const (
	EffectCreateAndStart  = "create_and_start"
	EffectCreateStopped   = "create_stopped"
	EffectAppliesNow      = "applies_now"
	EffectRestartRequired = "restart_required"
	EffectRestartNow      = "restart_now"
	EffectEnableBoot      = "enable_boot"
	EffectDisableBoot     = "disable_boot"
	EffectStopThenDelete  = "stop_then_delete"
	EffectNoChange        = "no_change"
	// EffectCreateUntouched: a unit of an externally owned object is
	// registered; nothing is started or stopped.
	EffectCreateUntouched = "create_untouched"
	// EffectDeleteConfigOnly: only the panel's configuration is removed;
	// the object keeps running as it is.
	EffectDeleteConfigOnly = "delete_config_only"
	// EffectBootSetting: the external boot setting changes (kind, from, to).
	EffectBootSetting = "boot_setting_change"
)

// Preflighter is implemented by providers that can check a spec against
// the system (files, directories) before it is saved. It must only read,
// and its results reveal facts about the server, so callers must run it
// only for principals allowed to make the change.
type Preflighter interface {
	Preflight(ctx context.Context, spec RawSpec) []PreflightIssue
}

// ConfigFingerprinter is implemented by providers that know which part of
// a spec affects the running process. Fingerprint returns a stable digest
// of exactly that part; the provider reports the fingerprint an instance
// was started with in Observation.RunFingerprint, and a difference means
// the unit needs a restart to apply its saved spec. Fields outside the
// fingerprint apply immediately.
type ConfigFingerprinter interface {
	Fingerprint(spec RawSpec) (string, error)
}
