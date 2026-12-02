// Package config loads the manager configuration: $OPS_HOME/config.yaml
// overlaid with OPS_* environment variables. The runtime directory is
// OPS_HOME; every path the manager uses is derived from it.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Aimang2002/operations/internal/core"
)

// FileName is the config file inside OPS_HOME.
const FileName = "config.yaml"

// DefaultListen is the default HTTP listen address (development port; the
// production config sets its own). The manager only listens on loopback by
// default.
const DefaultListen = "127.0.0.1:7790"

// Config is the manager configuration.
type Config struct {
	// Home is the runtime directory (OPS_HOME). Not read from the file.
	Home string `yaml:"-"`
	// Node is this machine's node name in unit ids.
	Node string `yaml:"node"`
	// Listen is the HTTP listen address (used from WP2 on).
	Listen string `yaml:"listen"`
	// LogLevel is debug, info, warn or error.
	LogLevel string `yaml:"log_level"`
	// Providers enables or disables providers by kind; all registered
	// providers are enabled unless listed with enabled: false.
	Providers map[string]ProviderConfig `yaml:"providers"`
	Reconcile ReconcileConfig           `yaml:"reconcile"`
	Jobs      JobsConfig                `yaml:"jobs"`
	Boot      BootConfig                `yaml:"boot"`
	// Flapping marks units that restart often (any provider).
	Flapping FlappingConfig `yaml:"flapping"`
	Logs     LogsConfig     `yaml:"logs"`
	HTTP     HTTPConfig     `yaml:"http"`
	Auth     AuthConfig     `yaml:"auth"`
	Stats    StatsConfig    `yaml:"stats"`
	Policy   PolicyConfig   `yaml:"policy"`
	// Approvals tunes approval tickets (SPEC-0007 3.2).
	Approvals ApprovalsConfig `yaml:"approvals"`
	// Redact adds patterns to the redactor of logs, events and diagnoses
	// (SPEC-0007 3.4).
	Redact RedactConfig `yaml:"redact"`
	// Host configures the host resource sampler (SPEC-0008).
	Host HostConfig `yaml:"host"`
}

// HostConfig configures the host resource sampler (SPEC-0008). The roots
// and nvidia_smi point development instances and tests at fixtures; on a
// real server they stay empty.
type HostConfig struct {
	// ProcRoot and SysRoot replace /proc and /sys (absolute paths).
	ProcRoot string `yaml:"proc_root"`
	SysRoot  string `yaml:"sys_root"`
	// NvidiaSMI is the nvidia-smi executable (default: from the PATH).
	NvidiaSMI string `yaml:"nvidia_smi"`
	// NetExclude are glob patterns of network interfaces to leave out;
	// when set it replaces the default [lo, veth*, br-*].
	NetExclude []string `yaml:"net_exclude"`
	// StatfsFile takes disk sizes from a fixture file instead of the file
	// systems ("<mount> <total> <used> <available>" per line; fixtures
	// only).
	StatfsFile string `yaml:"statfs_file"`
	// Interval between samples (default 5s, at least 1s).
	Interval core.Duration `yaml:"interval"`
}

// RedactConfig extends the built-in redaction rules.
type RedactConfig struct {
	// Patterns are Go regular expressions; matches are replaced with
	// [REDACTED:custom].
	Patterns []string `yaml:"patterns"`
}

// ApprovalsConfig tunes approval tickets.
type ApprovalsConfig struct {
	// Expiry is a ticket's lifetime (default 30m, 5m to 24h).
	Expiry core.Duration `yaml:"expiry"`
	// NightExpiry is the lifetime of a ticket created during the
	// notification quiet hours (default 8h, 5m to 24h); it lives at least
	// until the quiet hours end plus Expiry.
	NightExpiry core.Duration `yaml:"night_expiry"`
}

// HTTPConfig tunes the HTTP server.
type HTTPConfig struct {
	// SecureCookies adds the Secure flag to cookies; enable it when the
	// panel is reached through a TLS-terminating proxy.
	SecureCookies bool `yaml:"secure_cookies"`
	// TrustedProxies lists proxy addresses or CIDRs whose
	// X-Forwarded-For header is believed. Empty means the TCP peer is
	// always the client.
	TrustedProxies []string `yaml:"trusted_proxies"`
	// MaxBodyBytes limits request bodies (default 1 MiB).
	MaxBodyBytes int64 `yaml:"max_body_bytes"`
	// RateLimit is the sustained requests per second allowed per
	// principal or client address, with RateBurst as the burst.
	RateLimit float64 `yaml:"rate_limit"`
	RateBurst int     `yaml:"rate_burst"`
	// Timeouts of the server.
	ReadHeaderTimeout core.Duration `yaml:"read_header_timeout"`
	ReadTimeout       core.Duration `yaml:"read_timeout"`
	WriteTimeout      core.Duration `yaml:"write_timeout"`
	IdleTimeout       core.Duration `yaml:"idle_timeout"`
	// Heartbeat is the SSE keep-alive interval.
	Heartbeat core.Duration `yaml:"heartbeat"`
}

// PolicyConfig holds the instance-level policy settings. They can only be
// changed in the configuration file and applied by reloading or restarting
// the panel; no API changes them (ADR-0013).
type PolicyConfig struct {
	// AccessPath is how the deployment protects its access path units
	// (frpc): locked refuses every remote close, confirm (the default)
	// lets an admin session close one after typing its name, off treats
	// them like ordinary protected units.
	AccessPath string `yaml:"access_path"`
	// AccessPathRecoveryTimeout bounds a watchdog restart's wait for the
	// unit to come back before it is started once more (default 30s).
	AccessPathRecoveryTimeout core.Duration `yaml:"access_path_recovery_timeout"`
}

// AccessPathLevel parses policy.access_path (default confirm).
func (c PolicyConfig) AccessPathLevel() (core.AccessPathLevel, error) {
	if c.AccessPath == "" {
		return core.AccessPathConfirm, nil
	}
	return core.ParseAccessPathLevel(c.AccessPath)
}

// AuthConfig tunes authentication.
type AuthConfig struct {
	// SessionTTL is the lifetime of a browser session.
	SessionTTL core.Duration `yaml:"session_ttl"`
}

// StatsConfig tunes resource sampling.
type StatsConfig struct {
	Interval core.Duration `yaml:"interval"`
	Keep     int           `yaml:"keep"`
}

// ProviderConfig switches and tunes one provider.
type ProviderConfig struct {
	Enabled *bool `yaml:"enabled"`
	// Socket is the docker daemon's unix socket (docker only; default
	// /var/run/docker.sock).
	Socket string `yaml:"socket,omitempty"`
	// Timeout bounds each docker API call (docker only; default 10s).
	Timeout core.Duration `yaml:"timeout,omitempty"`
	// DiscoverInterval is the fallback rediscovery interval of a
	// discovering provider (default 60s; changes reported by the provider
	// trigger discovery at once).
	DiscoverInterval core.Duration `yaml:"discover_interval,omitempty"`
	// UserBus and SystemBus are the D-Bus addresses of the user and the
	// system manager (systemd only; default the session bus of the
	// manager's user and unix:path=/run/dbus/system_bus_socket). The
	// development instance points them at fake-systemd.
	UserBus   string `yaml:"user_bus,omitempty"`
	SystemBus string `yaml:"system_bus,omitempty"`
	// Journalctl is the journalctl executable (systemd only; default
	// "journalctl" from PATH).
	Journalctl string `yaml:"journalctl,omitempty"`
	// CgroupRoot is where cgroup v2 is mounted (systemd only; default
	// /sys/fs/cgroup).
	CgroupRoot string `yaml:"cgroup_root,omitempty"`
	// Systemctl and SystemdRun are the binaries of the automatic restore
	// timer (systemd only; default from PATH). The fake systemd replaces
	// them in tests and in the development instance.
	Systemctl  string `yaml:"systemctl,omitempty"`
	SystemdRun string `yaml:"systemd_run,omitempty"`
	// RecoveryStable is how long a unit must keep running after a restart
	// before an access path watchdog counts it as recovered (systemd only;
	// default 10s, ADR-0013). Tests shorten it.
	RecoveryStable core.Duration `yaml:"recovery_stable,omitempty"`
}

// Provider returns the configuration of one provider kind.
func (c Config) Provider(kind string) ProviderConfig { return c.Providers[kind] }

// ReconcileConfig tunes the reconciler.
type ReconcileConfig struct {
	// Interval of the full resync that backs up event-driven updates.
	Interval core.Duration `yaml:"interval"`
}

// JobsConfig tunes the job engine.
type JobsConfig struct {
	// StepTimeout bounds one unit action.
	StepTimeout core.Duration `yaml:"step_timeout"`
	// IdempotencyTTL is how long idempotency keys are remembered.
	IdempotencyTTL core.Duration `yaml:"idempotency_ttl"`
	// HealthyWaitTimeout bounds waiting for a "healthy" dependency.
	HealthyWaitTimeout core.Duration `yaml:"healthy_wait_timeout"`
}

// FlappingConfig: at least Restarts restarts within Window make a unit
// "flapping" (defaults 3 in 10m).
type FlappingConfig struct {
	Restarts int           `yaml:"restarts"`
	Window   core.Duration `yaml:"window"`
}

// BootConfig tunes boot session tracking.
type BootConfig struct {
	// SettleTimeout ends a boot session even if some enabled units never
	// became ready.
	SettleTimeout core.Duration `yaml:"settle_timeout"`
	// StablePeriod is how long a unit without a health check must keep
	// running before a boot counts it as ready.
	StablePeriod core.Duration `yaml:"stable_period"`
}

// LogsConfig tunes managed log files.
type LogsConfig struct {
	// RotateCheck is how often log sizes are checked for rotation.
	RotateCheck core.Duration `yaml:"rotate_check"`
}

// Default returns the configuration used when nothing is set.
func Default(home string) Config {
	return Config{
		Home:      home,
		Node:      core.LocalNode,
		Listen:    DefaultListen,
		LogLevel:  "info",
		Reconcile: ReconcileConfig{Interval: core.Duration(30 * time.Second)},
		Jobs: JobsConfig{
			StepTimeout:        core.Duration(2 * time.Minute),
			IdempotencyTTL:     core.Duration(24 * time.Hour),
			HealthyWaitTimeout: core.Duration(2 * time.Minute),
		},
		Boot:     BootConfig{SettleTimeout: core.Duration(5 * time.Minute), StablePeriod: core.Duration(10 * time.Second)},
		Flapping: FlappingConfig{Restarts: 3, Window: core.Duration(10 * time.Minute)},
		Logs:     LogsConfig{RotateCheck: core.Duration(10 * time.Second)},
		HTTP: HTTPConfig{
			MaxBodyBytes: 1 << 20, RateLimit: 20, RateBurst: 60,
			ReadHeaderTimeout: core.Duration(10 * time.Second), ReadTimeout: core.Duration(30 * time.Second),
			WriteTimeout: core.Duration(60 * time.Second), IdleTimeout: core.Duration(120 * time.Second),
			Heartbeat: core.Duration(15 * time.Second),
		},
		Auth:   AuthConfig{SessionTTL: core.Duration(24 * time.Hour)},
		Policy: PolicyConfig{AccessPath: string(core.AccessPathConfirm), AccessPathRecoveryTimeout: core.Duration(30 * time.Second)},
		Stats:  StatsConfig{Interval: core.Duration(10 * time.Second), Keep: 360},
		Approvals: ApprovalsConfig{Expiry: core.Duration(core.DefaultApprovalExpiry),
			NightExpiry: core.Duration(core.DefaultNightApprovalExpiry)},
		Host: HostConfig{Interval: core.Duration(5 * time.Second)},
	}
}

// Getenv looks up an environment variable.
type Getenv func(string) string

// ResolveHome returns OPS_HOME, falling back to the directory that contains
// the running executable (the production layout keeps the binary inside
// its runtime directory).
func ResolveHome(getenv Getenv) (string, error) {
	if h := getenv("OPS_HOME"); h != "" {
		return filepath.Abs(h)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve OPS_HOME: %w", err)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", fmt.Errorf("resolve OPS_HOME: %w", err)
	}
	return filepath.Dir(exe), nil
}

// Load reads home/config.yaml (optional) and applies environment overrides.
func Load(home string, getenv Getenv) (Config, error) {
	cfg := Default(home)
	data, err := os.ReadFile(filepath.Join(home, FileName))
	switch {
	case err == nil:
		dec := yaml.NewDecoder(bytes.NewReader(data))
		dec.KnownFields(true)
		if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
			return Config{}, fmt.Errorf("parse %s: %w", filepath.Join(home, FileName), err)
		}
		cfg.Home = home
	case errors.Is(err, os.ErrNotExist):
	default:
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	if v := getenv("OPS_NODE"); v != "" {
		cfg.Node = v
	}
	if v := getenv("OPS_LISTEN"); v != "" {
		cfg.Listen = v
	}
	if v := getenv("OPS_LOG_LEVEL"); v != "" {
		cfg.LogLevel = v
	}
	if v := getenv("OPS_RECONCILE_INTERVAL"); v != "" {
		if err := cfg.Reconcile.Interval.UnmarshalText([]byte(v)); err != nil {
			return Config{}, fmt.Errorf("OPS_RECONCILE_INTERVAL: %w", err)
		}
	}
	return cfg, cfg.Validate()
}

// Validate checks the configuration.
func (c Config) Validate() error {
	v := &core.ValidationError{}
	if c.Home == "" || !filepath.IsAbs(c.Home) {
		v.Add("home", "OPS_HOME must be an absolute path")
	}
	if _, err := core.NewUnitID(c.Node, "x", "x"); err != nil {
		v.Add("node", "invalid node name %q", c.Node)
	}
	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		v.Add("listen", "invalid address %q: %v", c.Listen, err)
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		v.Add("log_level", "must be debug, info, warn or error")
	}
	if c.Reconcile.Interval.D() < time.Second {
		v.Add("reconcile.interval", "must be at least 1s")
	}
	if c.Jobs.StepTimeout.D() <= 0 || c.Jobs.IdempotencyTTL.D() <= 0 || c.Jobs.HealthyWaitTimeout.D() <= 0 {
		v.Add("jobs", "timeouts must be positive")
	}
	if c.Boot.SettleTimeout.D() <= 0 {
		v.Add("boot.settle_timeout", "must be positive")
	}
	for kind, pc := range c.Providers {
		if pc.Socket != "" && !filepath.IsAbs(pc.Socket) {
			v.Add("providers."+kind+".socket", "must be an absolute path")
		}
		if pc.RecoveryStable.D() < 0 {
			v.Add("providers."+kind+".recovery_stable", "must not be negative")
		}
		if pc.Timeout.D() < 0 {
			v.Add("providers."+kind+".timeout", "must not be negative")
		}
		if d := pc.DiscoverInterval.D(); d != 0 && d < time.Second {
			v.Add("providers."+kind+".discover_interval", "must be at least 1s")
		}
		for _, f := range [][2]string{{"journalctl", pc.Journalctl}, {"cgroup_root", pc.CgroupRoot},
			{"systemctl", pc.Systemctl}, {"systemd_run", pc.SystemdRun}} {
			if f[1] != "" && !filepath.IsAbs(f[1]) {
				v.Add("providers."+kind+"."+f[0], "must be an absolute path")
			}
		}
		for _, f := range [][2]string{{"user_bus", pc.UserBus}, {"system_bus", pc.SystemBus}} {
			if f[1] != "" && !strings.HasPrefix(f[1], "unix:") {
				v.Add("providers."+kind+"."+f[0], "must be a unix: D-Bus address (unix:path=/run/user/1000/bus)")
			}
		}
	}
	if c.Flapping.Restarts < 1 || c.Flapping.Window.D() < time.Second {
		v.Add("flapping", "restarts must be at least 1 and window at least 1s")
	}
	if c.Boot.StablePeriod.D() < 0 {
		v.Add("boot.stable_period", "must not be negative")
	}
	if c.Logs.RotateCheck.D() <= 0 {
		v.Add("logs.rotate_check", "must be positive")
	}
	if _, err := c.TrustedProxyPrefixes(); err != nil {
		v.Add("http.trusted_proxies", "%v", err)
	}
	if c.HTTP.MaxBodyBytes <= 0 || c.HTTP.RateLimit <= 0 || c.HTTP.RateBurst <= 0 {
		v.Add("http", "max_body_bytes, rate_limit and rate_burst must be positive")
	}
	if c.HTTP.ReadHeaderTimeout.D() <= 0 || c.HTTP.ReadTimeout.D() <= 0 || c.HTTP.WriteTimeout.D() <= 0 || c.HTTP.IdleTimeout.D() <= 0 || c.HTTP.Heartbeat.D() <= 0 {
		v.Add("http", "timeouts and heartbeat must be positive")
	}
	if _, err := c.Policy.AccessPathLevel(); err != nil {
		v.Add("policy.access_path", "%v", err)
	}
	if c.Policy.AccessPathRecoveryTimeout.D() <= 0 {
		v.Add("policy.access_path_recovery_timeout", "must be positive")
	}
	if c.Auth.SessionTTL.D() < time.Minute {
		v.Add("auth.session_ttl", "must be at least 1m")
	}
	if c.Stats.Interval.D() < time.Second || c.Stats.Keep <= 0 {
		v.Add("stats", "interval must be at least 1s and keep positive")
	}
	for i, p := range c.Redact.Patterns {
		if _, err := regexp.Compile(p); err != nil {
			v.Add(fmt.Sprintf("redact.patterns[%d]", i), "%v", err)
		}
	}
	for _, f := range [][2]string{{"proc_root", c.Host.ProcRoot}, {"sys_root", c.Host.SysRoot},
		{"nvidia_smi", c.Host.NvidiaSMI}, {"statfs_file", c.Host.StatfsFile}} {
		if f[1] != "" && !filepath.IsAbs(f[1]) {
			v.Add("host."+f[0], "must be an absolute path")
		}
	}
	if c.Host.Interval.D() < time.Second {
		v.Add("host.interval", "must be at least 1s")
	}
	for i, p := range c.Host.NetExclude {
		if _, err := path.Match(p, ""); err != nil || p == "" {
			v.Add(fmt.Sprintf("host.net_exclude[%d]", i), "invalid pattern %q", p)
		}
	}
	for name, d := range map[string]time.Duration{"approvals.expiry": c.Approvals.Expiry.D(), "approvals.night_expiry": c.Approvals.NightExpiry.D()} {
		if d < core.MinApprovalExpiry || d > core.MaxApprovalExpiry {
			v.Add(name, "must be between 5m and 24h")
		}
	}
	return v.Err()
}

// TrustedProxyPrefixes parses http.trusted_proxies (addresses or CIDRs).
func (c Config) TrustedProxyPrefixes() ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, s := range c.HTTP.TrustedProxies {
		if p, err := netip.ParsePrefix(s); err == nil {
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("%q is neither an address nor a CIDR", s)
		}
		out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
	}
	return out, nil
}

// CLITokenPath is OPS_HOME/cli-token: the local CLI's API token (0600).
func (c Config) CLITokenPath() string { return filepath.Join(c.Home, "cli-token") }

// HTTPAddrPath is OPS_HOME/run/http.addr: the address the running manager
// listens on, written by ops serve for local CLI clients.
func (c Config) HTTPAddrPath() string { return filepath.Join(c.RunDir(), "http.addr") }

// SocketPath is OPS_HOME/run/ops.sock: the local channel (mode 0600),
// where processes of the manager's own user are the local admin
// (SPEC-0005 3.3).
func (c Config) SocketPath() string { return filepath.Join(c.RunDir(), "ops.sock") }

// ProviderEnabled reports whether a provider kind is enabled.
func (c Config) ProviderEnabled(kind string) bool {
	p, ok := c.Providers[kind]
	return !ok || p.Enabled == nil || *p.Enabled
}

// UnitsDir is OPS_HOME/units.d.
func (c Config) UnitsDir() string { return filepath.Join(c.Home, "units.d") }

// GroupsDir is OPS_HOME/groups.d.
func (c Config) GroupsDir() string { return filepath.Join(c.Home, "groups.d") }

// DatabasePath is OPS_HOME/data/ops.db.
func (c Config) DatabasePath() string { return filepath.Join(c.Home, "data", "ops.db") }

// LogsDir is OPS_HOME/logs.
func (c Config) LogsDir() string { return filepath.Join(c.Home, "logs") }

// RunDir is OPS_HOME/run (process run state, the manager lock).
func (c Config) RunDir() string { return filepath.Join(c.Home, "run") }

// SecretsPath is OPS_HOME/secrets.yaml.
func (c Config) SecretsPath() string { return filepath.Join(c.Home, "secrets.yaml") }
