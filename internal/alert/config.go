package alert

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/fsutil"
)

// Built-in rule names (SPEC-0006 3.2). Each is also its evaluator's kind.
const (
	RuleUnitDown            = "unit_down"
	RuleUnitShouldStop      = "unit_should_stop"
	RuleUnitUnhealthy       = "unit_unhealthy"
	RuleUnitFlapping        = "unit_flapping"
	RuleUnitMissing         = "unit_missing"
	RuleProviderUnavailable = "provider_unavailable"
	RuleBootNotReady        = "boot_not_ready"
	RuleManagerRestarted    = "manager_restarted"
	RuleDiskUsage           = "disk_usage"
	RuleAccessPathDegraded  = "access_path_degraded"
	// RuleDataDiskLow: the disk of the panel's data directory is below
	// the low mark of the disk guard (SPEC-0013 A5).
	RuleDataDiskLow = "data_disk_low"
	// RuleBootReport is not an alert rule: routes match it to send the
	// boot report of a boot where every unit became ready.
	RuleBootReport = "boot_report"
	// RuleTest marks channel test messages.
	RuleTest = "test"
)

// RulesDir and NotifyFileName live in ELYSIAN_HOME.
const (
	RulesDir       = "alerts.d"
	NotifyFileName = "notify.yaml"
)

// BuiltinRules returns the default built-in rules in display order. home
// is ELYSIAN_HOME (disk_usage watches / and the partition holding it).
func BuiltinRules(home string) []core.AlertRule {
	d := func(x time.Duration) core.Duration { return core.Duration(x) }
	mounts := []any{"/"}
	if home != "" && home != "/" {
		mounts = append(mounts, home)
	}
	out := []core.AlertRule{
		{ID: RuleUnitDown, Severity: core.SeverityWarning, For: d(2 * time.Minute)},
		{ID: RuleUnitShouldStop, Severity: core.SeverityInfo, For: d(5 * time.Minute)},
		{ID: RuleUnitUnhealthy, Severity: core.SeverityWarning, For: d(time.Minute)},
		{ID: RuleUnitFlapping, Severity: core.SeverityCritical},
		{ID: RuleUnitMissing, Severity: core.SeverityWarning, For: d(time.Minute)},
		{ID: RuleProviderUnavailable, Severity: core.SeverityWarning, For: d(2 * time.Minute)},
		{ID: RuleBootNotReady, Severity: core.SeverityCritical},
		{ID: RuleManagerRestarted, Severity: core.SeverityWarning},
		{ID: RuleDiskUsage, Severity: core.SeverityWarning, For: d(0),
			Params: map[string]any{"mounts": mounts, "warning_percent": 90.0, "critical_percent": 95.0}},
		{ID: RuleAccessPathDegraded, Severity: core.SeverityCritical, For: d(2 * time.Minute),
			Params: map[string]any{"ignore_proxies": []any{}}},
		{ID: RuleDataDiskLow, Severity: core.SeverityCritical, For: d(0)},
		// SPEC-0008 3.4: the host itself.
		{ID: RuleHostMemoryLow, Severity: core.SeverityWarning, For: d(5 * time.Minute),
			Params: map[string]any{"warning_available_percent": 10.0, "critical_available_percent": 5.0}},
		{ID: RuleHostCPUSaturated, Severity: core.SeverityWarning, For: d(10 * time.Minute),
			Params: map[string]any{"percent": 95.0}},
		{ID: RuleGPUOverheat, Severity: core.SeverityWarning, For: d(2 * time.Minute),
			Params: map[string]any{"warning_celsius": 85.0, "critical_celsius": 92.0}},
		{ID: RulePowerOnBattery, Severity: core.SeverityCritical, For: d(30 * time.Second),
			Params: map[string]any{"battery_low_percent": 20.0}},
	}
	for i := range out {
		out[i].Kind, out[i].Builtin, out[i].Enabled = out[i].ID, true, true
	}
	return out
}

// RuleOverride is what alerts.d/<rule>.yaml stores: only the fields the
// owner changed.
type RuleOverride struct {
	Enabled  *bool          `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Severity core.Severity  `yaml:"severity,omitempty" json:"severity,omitempty"`
	For      *core.Duration `yaml:"for,omitempty" json:"for,omitempty"`
	Params   map[string]any `yaml:"params,omitempty" json:"params,omitempty"`
}

// loadRules returns the effective rules: built-in defaults overlaid with
// alerts.d/*.yaml. Problems name files that were skipped.
func loadRules(home string) (rules []core.AlertRule, problems []string) {
	rules = BuiltinRules(home)
	dir := filepath.Join(home, RulesDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			problems = append(problems, fmt.Sprintf("%s: %v", RulesDir, err))
		}
		return rules, problems
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".yaml") {
			continue
		}
		id := strings.TrimSuffix(name, ".yaml")
		i := slices.IndexFunc(rules, func(r core.AlertRule) bool { return r.ID == id })
		if i < 0 {
			problems = append(problems, fmt.Sprintf("%s/%s: unknown rule %q", RulesDir, name, id))
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s/%s: %v", RulesDir, name, err))
			continue
		}
		var o RuleOverride
		if err := yaml.Unmarshal(data, &o); err != nil {
			problems = append(problems, fmt.Sprintf("%s/%s: %v", RulesDir, name, err))
			continue
		}
		r, err := applyOverride(rules[i], o)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s/%s: %v", RulesDir, name, err))
			continue
		}
		rules[i] = r
	}
	return rules, problems
}

// applyOverride validates o and applies it to r.
func applyOverride(r core.AlertRule, o RuleOverride) (core.AlertRule, error) {
	if o.Enabled != nil {
		r.Enabled = *o.Enabled
	}
	if o.Severity != "" {
		if !o.Severity.Valid() {
			return r, core.Errorf(core.CodeInvalidArgument, "severity must be info, warning or critical")
		}
		r.Severity = o.Severity
	}
	if o.For != nil {
		if o.For.D() < 0 || o.For.D() > 24*time.Hour {
			return r, core.Errorf(core.CodeInvalidArgument, "for must be between 0s and 24h")
		}
		r.For = *o.For
	}
	if len(o.Params) > 0 {
		merged := map[string]any{}
		for k, v := range r.Params {
			merged[k] = v
		}
		for k, v := range o.Params {
			if _, known := r.Params[k]; !known {
				return r, core.Errorf(core.CodeInvalidArgument, "rule %s has no parameter %q", r.ID, k)
			}
			merged[k] = v
		}
		if err := validateParams(r.ID, merged); err != nil {
			return r, err
		}
		r.Params = merged
	}
	return r, nil
}

func validateParams(rule string, p map[string]any) error {
	switch rule {
	case RuleDiskUsage:
		w, ok1 := paramFloat(p, "warning_percent")
		c, ok2 := paramFloat(p, "critical_percent")
		if !ok1 || !ok2 || w <= 0 || c <= 0 || w > 100 || c > 100 || w > c {
			return core.NewError(core.CodeInvalidArgument, "warning_percent and critical_percent must be between 0 and 100, warning not above critical")
		}
		mounts, ok := paramStrings(p, "mounts")
		if !ok || len(mounts) == 0 {
			return core.NewError(core.CodeInvalidArgument, "mounts must list at least one absolute path")
		}
		for _, m := range mounts {
			if !filepath.IsAbs(m) {
				return core.Errorf(core.CodeInvalidArgument, "mount %q is not an absolute path", m)
			}
		}
	case RuleAccessPathDegraded:
		if _, ok := paramStrings(p, "ignore_proxies"); !ok {
			return core.NewError(core.CodeInvalidArgument, "ignore_proxies must be a list of proxy names")
		}
	default:
		return validateHostParams(rule, p)
	}
	return nil
}

// saveRuleOverride writes alerts.d/<rule>.yaml (removing it when o is
// empty).
func saveRuleOverride(home, rule string, o RuleOverride) error {
	dir := filepath.Join(home, RulesDir)
	path := filepath.Join(dir, rule+".yaml")
	if o.Enabled == nil && o.Severity == "" && o.For == nil && len(o.Params) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", path, err)
		}
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	data, err := yaml.Marshal(o)
	if err != nil {
		return fmt.Errorf("encode rule: %w", err)
	}
	header := "# Override of the built-in alert rule " + rule + " (SPEC-0006); only changed fields.\n"
	return fsutil.AtomicWrite(path, append([]byte(header), data...), 0o600)
}

// diffOverride returns the override that turns the default def into r.
func diffOverride(def, r core.AlertRule) RuleOverride {
	var o RuleOverride
	if r.Enabled != def.Enabled {
		v := r.Enabled
		o.Enabled = &v
	}
	if r.Severity != def.Severity {
		o.Severity = r.Severity
	}
	if r.For != def.For {
		v := r.For
		o.For = &v
	}
	for k, v := range r.Params {
		if fmt.Sprint(def.Params[k]) != fmt.Sprint(v) {
			if o.Params == nil {
				o.Params = map[string]any{}
			}
			o.Params[k] = v
		}
	}
	return o
}

func paramFloat(p map[string]any, key string) (float64, bool) {
	switch v := p[key].(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	}
	return 0, false
}

func paramStrings(p map[string]any, key string) ([]string, bool) {
	switch v := p[key].(type) {
	case nil:
		return nil, true
	case []string:
		return v, true
	case []any:
		out := make([]string, 0, len(v))
		for _, x := range v {
			s, ok := x.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	}
	return nil, false
}

// --- notify.yaml ----------------------------------------------------------------

// QuietHours is the night window in which only critical notifications are
// sent; the rest is summarized when it ends (server time zone).
type QuietHours struct {
	Enabled bool   `yaml:"enabled" json:"enabled"`
	Start   string `yaml:"start" json:"start"` // "23:00"
	End     string `yaml:"end" json:"end"`     // "08:00"
}

// NotifyConfig is $ELYSIAN_HOME/notify.yaml.
type NotifyConfig struct {
	// PublicURL is the panel's address in notification links
	// ("https://ops.example.com"); empty leaves links out.
	PublicURL  string               `yaml:"public_url,omitempty" json:"public_url"`
	Channels   []core.ChannelConfig `yaml:"channels" json:"channels"`
	Routes     []core.Route         `yaml:"routes" json:"routes"`
	QuietHours QuietHours           `yaml:"quiet_hours" json:"quiet_hours"`
	// SentinelNote describes the external sentinel (display only).
	SentinelNote string `yaml:"sentinel_note,omitempty" json:"sentinel_note"`
	// Runbooks are the automatic remediations of alerts (SPEC-0007 3.6);
	// every one is off until enabled.
	Runbooks []Runbook `yaml:"runbooks,omitempty" json:"runbooks"`
}

// Runbook binds alert rules to automatic actions on the units they are
// about (SPEC-0007 3.6). While an alert it matches fires, the panel acts
// itself under system:alert/<rule> with a grant limited to the alert's
// unit and these actions, through the job engine and the policy layer.
type Runbook struct {
	Name  string   `yaml:"name" json:"name"`
	Rules []string `yaml:"rules" json:"rules"`
	// The units it may act on: unit ids, whole providers, or all.
	Units     []string `yaml:"units,omitempty" json:"units,omitempty"`
	Providers []string `yaml:"providers,omitempty" json:"providers,omitempty"`
	All       bool     `yaml:"all,omitempty" json:"all,omitempty"`
	// Actions run in order, each up to MaxAttempts times.
	Actions []RunbookAction `yaml:"actions" json:"actions"`
	// Cooldown: after an automatic action on a unit, none follows for
	// this long (default 10m), also across alerts: the policy layer's
	// cooldown_per_unit, so a unit that keeps failing is not restarted in
	// a loop. Attempts of one alert wait at least this long apart.
	Cooldown core.Duration `yaml:"cooldown,omitempty" json:"cooldown,omitempty"`
	Enabled  bool          `yaml:"enabled" json:"enabled"`
}

// RunbookAction is one step of a runbook.
type RunbookAction struct {
	// Action is restart or start (units:control); nothing that closes a
	// unit can be automatic.
	Action      string        `yaml:"action" json:"action"`
	MaxAttempts int           `yaml:"max_attempts,omitempty" json:"max_attempts,omitempty"`
	WaitBefore  core.Duration `yaml:"wait_before,omitempty" json:"wait_before,omitempty"`
}

// DefaultRunbookCooldown is a runbook's cooldown when it sets none.
const DefaultRunbookCooldown = 10 * time.Minute

// cooldown is the runbook's cooldown with the default applied.
func (b Runbook) cooldown() time.Duration {
	if b.Cooldown.D() > 0 {
		return b.Cooldown.D()
	}
	return DefaultRunbookCooldown
}

// steps flattens the actions into attempts: one entry per attempt.
func (b Runbook) steps() []RunbookAction {
	var out []RunbookAction
	for _, a := range b.Actions {
		n := a.MaxAttempts
		if n <= 0 {
			n = 1
		}
		for i := 0; i < n; i++ {
			out = append(out, a)
		}
	}
	return out
}

// covers reports whether the runbook may act on the unit.
func (b Runbook) covers(id core.UnitID) bool {
	return !id.IsZero() && (b.All || slices.Contains(b.Units, id.String()) || slices.Contains(b.Providers, id.Provider))
}

// validateRunbooks checks the runbooks of notify.yaml.
func validateRunbooks(list []Runbook) error {
	names := map[string]bool{}
	for _, b := range list {
		if b.Name == "" || names[b.Name] || strings.ContainsAny(b.Name, " /\t\n") {
			return core.Errorf(core.CodeInvalidArgument, "runbook name %q is empty, invalid or listed twice", b.Name)
		}
		names[b.Name] = true
		if len(b.Rules) == 0 {
			return core.Errorf(core.CodeInvalidArgument, "runbook %s: name at least one alert rule", b.Name)
		}
		if len(b.Actions) == 0 {
			return core.Errorf(core.CodeInvalidArgument, "runbook %s: name at least one action", b.Name)
		}
		for _, u := range b.Units {
			if _, err := core.ParseUnitID(u); err != nil {
				return core.Errorf(core.CodeInvalidArgument, "runbook %s: unit %q is not a unit id", b.Name, u)
			}
		}
		if d := b.Cooldown.D(); d < 0 || d > 24*time.Hour {
			return core.Errorf(core.CodeInvalidArgument, "runbook %s: cooldown must be between 0 and 24h", b.Name)
		}
		for _, a := range b.Actions {
			if a.Action != "restart" && a.Action != "start" {
				return core.Errorf(core.CodeInvalidArgument, "runbook %s: action %q (only restart and start can be automatic)", b.Name, a.Action)
			}
			if a.MaxAttempts < 0 || a.MaxAttempts > 5 {
				return core.Errorf(core.CodeInvalidArgument, "runbook %s: max_attempts must be between 1 and 5", b.Name)
			}
			if d := a.WaitBefore.D(); d < 0 || d > time.Hour {
				return core.Errorf(core.CodeInvalidArgument, "runbook %s: wait_before must be between 0 and 1h", b.Name)
			}
		}
	}
	return nil
}

// DefaultNotifyConfig is used when notify.yaml does not exist: QQ plus the
// independent channels for critical, QQ for warning and the boot report,
// nothing for info; none of the channels has a secret yet.
func DefaultNotifyConfig() NotifyConfig {
	return NotifyConfig{
		Channels: []core.ChannelConfig{
			// No URL and no QQ number yet: the owner fills them in (B1),
			// so a fresh install never sends anywhere by itself.
			{Name: "qq", Type: "qq", SecretRef: "onebot_token"},
			{Name: "bark", Type: "bark", SecretRef: "bark_key"},
			{Name: "serverchan", Type: "serverchan", SecretRef: "serverchan_key"},
		},
		Routes: []core.Route{
			{Name: "critical", Match: core.RouteMatch{Severities: []core.Severity{core.SeverityCritical}}, Channels: []string{"qq", "bark", "serverchan"}},
			{Name: "warning", Match: core.RouteMatch{Severities: []core.Severity{core.SeverityWarning}}, Channels: []string{"qq"}},
			{Name: "boot-report", Match: core.RouteMatch{Rules: []string{RuleBootReport}}, Channels: []string{"qq"}},
			{Name: "approval", Match: core.RouteMatch{Rules: []string{RuleApproval}}, Channels: []string{"qq"}},
		},
		// The runbook of SPEC-0007 3.6, off and acting on no unit until the
		// owner names one and enables it.
		Runbooks: []Runbook{{Name: "restart-once", Rules: []string{RuleUnitDown, RuleUnitUnhealthy}, Units: []string{},
			Actions: []RunbookAction{{Action: "restart", MaxAttempts: 1, WaitBefore: core.Duration(2 * time.Minute)}}}},
		QuietHours: QuietHours{Enabled: true, Start: "23:00", End: "08:00"},
	}
}

// loadNotifyConfig reads notify.yaml (the default when it is missing).
func loadNotifyConfig(home string) (NotifyConfig, error) {
	data, err := os.ReadFile(filepath.Join(home, NotifyFileName))
	if errors.Is(err, fs.ErrNotExist) {
		return DefaultNotifyConfig(), nil
	}
	if err != nil {
		return DefaultNotifyConfig(), fmt.Errorf("read %s: %w", NotifyFileName, err)
	}
	var c NotifyConfig
	if err := yaml.Unmarshal(data, &c); err != nil {
		return DefaultNotifyConfig(), fmt.Errorf("%s: %w", NotifyFileName, err)
	}
	if c.Channels == nil {
		c.Channels = []core.ChannelConfig{}
	}
	if c.Routes == nil {
		c.Routes = []core.Route{}
	}
	if _, _, err := parseQuiet(c.QuietHours); err != nil {
		return DefaultNotifyConfig(), fmt.Errorf("%s: %w", NotifyFileName, err)
	}
	if err := validateRunbooks(c.Runbooks); err != nil {
		// Fail closed: a broken runbook section turns every runbook off.
		c.Runbooks = nil
		return c, fmt.Errorf("%s: runbooks: %w", NotifyFileName, err)
	}
	if c.Runbooks == nil {
		c.Runbooks = []Runbook{}
	}
	return c, nil
}

func saveNotifyConfig(home string, c NotifyConfig) error {
	data, err := yaml.Marshal(c)
	if err != nil {
		return fmt.Errorf("encode %s: %w", NotifyFileName, err)
	}
	header := "# Notification channels, routes and quiet hours (SPEC-0006 3.4).\n" +
		"# Secrets are never written here: secret_ref names an entry of secrets.yaml (mode 0600).\n"
	return fsutil.AtomicWrite(filepath.Join(home, NotifyFileName), append([]byte(header), data...), 0o600)
}

// parseQuiet returns the window's start and end as minutes after midnight.
func parseQuiet(q QuietHours) (start, end int, err error) {
	if !q.Enabled && q.Start == "" && q.End == "" {
		return 0, 0, nil
	}
	p := func(s string) (int, error) {
		t, err := time.Parse("15:04", s)
		if err != nil {
			return 0, core.Errorf(core.CodeInvalidArgument, "quiet hours: %q is not HH:MM", s)
		}
		return t.Hour()*60 + t.Minute(), nil
	}
	if start, err = p(q.Start); err != nil {
		return 0, 0, err
	}
	if end, err = p(q.End); err != nil {
		return 0, 0, err
	}
	if start == end {
		return 0, 0, core.NewError(core.CodeInvalidArgument, "quiet hours: start and end must differ")
	}
	return start, end, nil
}

// quietWindow returns the quiet window that contains now (in is true), or
// the last one that ended before now (in is false). ok is false when quiet
// hours are off.
func quietWindow(q QuietHours, now time.Time) (from, to time.Time, in, ok bool) {
	if !q.Enabled {
		return time.Time{}, time.Time{}, false, false
	}
	s, e, err := parseQuiet(q)
	if err != nil {
		return time.Time{}, time.Time{}, false, false
	}
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	at := func(d time.Time, min int) time.Time { return d.Add(time.Duration(min) * time.Minute) }
	// Candidate windows starting yesterday, today and tomorrow.
	var last [2]time.Time
	for off := -1; off <= 1; off++ {
		d := day.AddDate(0, 0, off)
		f := at(d, s)
		t := at(d, e)
		if e <= s {
			t = at(d.AddDate(0, 0, 1), e)
		}
		if !now.Before(f) && now.Before(t) {
			return f, t, true, true
		}
		if !t.After(now) {
			last = [2]time.Time{f, t}
		}
	}
	return last[0], last[1], false, true
}

// validateNotify checks channels and routes for PUT requests. With
// channels false only the channel names count (a route edit is not refused
// because a default channel is not filled in yet).
func validateNotify(c NotifyConfig, kinds map[string]core.NotifierFactory, channels bool) error {
	names := map[string]bool{}
	for _, ch := range c.Channels {
		if !channels {
			names[ch.Name] = true
			continue
		}
		if ch.Name == "" || strings.ContainsAny(ch.Name, " /\t\n") {
			return core.Errorf(core.CodeInvalidArgument, "channel name %q is invalid", ch.Name)
		}
		if names[ch.Name] {
			return core.Errorf(core.CodeInvalidArgument, "channel %q is listed twice", ch.Name)
		}
		names[ch.Name] = true
		f, ok := kinds[ch.Type]
		if !ok {
			known := make([]string, 0, len(kinds))
			for k := range kinds {
				known = append(known, k)
			}
			sort.Strings(known)
			return core.Errorf(core.CodeInvalidArgument, "channel %s: unknown type %q (known: %s)", ch.Name, ch.Type, strings.Join(known, ", "))
		}
		if _, err := f.New(ch, nil); err != nil {
			return err
		}
		if ch.DependsOnUnit != "" {
			if _, err := core.ParseUnitID(ch.DependsOnUnit); err != nil {
				return core.Errorf(core.CodeInvalidArgument, "channel %s: depends_on_unit must be a unit id (node/provider/name)", ch.Name)
			}
		}
	}
	if c.PublicURL != "" && !strings.HasPrefix(c.PublicURL, "https://") && !strings.HasPrefix(c.PublicURL, "http://") {
		return core.NewError(core.CodeInvalidArgument, "public_url must start with https:// or http://")
	}
	routeNames := map[string]bool{}
	for _, r := range c.Routes {
		if r.Name == "" || routeNames[r.Name] {
			return core.Errorf(core.CodeInvalidArgument, "route name %q is empty or listed twice", r.Name)
		}
		routeNames[r.Name] = true
		for _, s := range r.Match.Severities {
			if !s.Valid() {
				return core.Errorf(core.CodeInvalidArgument, "route %s: unknown severity %q", r.Name, s)
			}
		}
		for _, ch := range r.Channels {
			if !names[ch] {
				return core.Errorf(core.CodeInvalidArgument, "route %s: channel %q is not defined", r.Name, ch)
			}
		}
	}
	if _, _, err := parseQuiet(c.QuietHours); err != nil {
		return err
	}
	return validateRunbooks(c.Runbooks)
}
