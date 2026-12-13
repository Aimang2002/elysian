// Package config loads the manager configuration: $ELYSIAN_HOME/config.yaml
// overlaid with ELYSIAN_* environment variables. The runtime directory is
// ELYSIAN_HOME; every path the manager uses is derived from it.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Aimang2002/elysian/internal/core"
)

// FileName is the config file inside ELYSIAN_HOME.
const FileName = "config.yaml"

// DefaultListen is the default HTTP listen address (development port; the
// production config sets its own). The manager only listens on loopback by
// default.
const DefaultListen = "127.0.0.1:7790"

// Config is the manager configuration.
type Config struct {
	// Home is the runtime directory (ELYSIAN_HOME). Not read from the file.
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
	// TLS makes the panel serve HTTPS itself (SPEC-0013 C1).
	TLS    TLSConfig    `yaml:"tls"`
	Auth   AuthConfig   `yaml:"auth"`
	Stats  StatsConfig  `yaml:"stats"`
	Policy PolicyConfig `yaml:"policy"`
	// Approvals tunes approval tickets (SPEC-0007 3.2).
	Approvals ApprovalsConfig `yaml:"approvals"`
	// Redact adds patterns to the redactor of logs, events and diagnoses
	// (SPEC-0007 3.4).
	Redact RedactConfig `yaml:"redact"`
	// Host configures the host resource sampler (SPEC-0008).
	Host HostConfig `yaml:"host"`
	// Retention bounds how long events and audit records are kept
	// (SPEC-0012 3.3).
	Retention RetentionConfig `yaml:"retention"`
	// MemoryLimitMiB is the Go runtime's soft memory limit in MiB
	// (SPEC-0013 A4; default 256, at least 64). Near it the garbage
	// collector works harder instead of letting the heap grow; it is not
	// a hard cap. An explicit GOMEMLIMIT environment variable wins.
	MemoryLimitMiB int `yaml:"memory_limit_mib"`
}

// DefaultMemoryLimitMiB is the default soft memory limit.
const DefaultMemoryLimitMiB = 256

// RetentionConfig is how long the events and audit tables keep their
// rows; older rows are deleted every hour.
type RetentionConfig struct {
	// Events: default 90d, at least 7d.
	Events Period `yaml:"events"`
	// Audit: default 400d, at least 30d.
	Audit Period `yaml:"audit"`
	// Metrics: the host's and the units' resource minutes and the host's
	// aggregates (SPEC-0019); default 30d, from 1d to 400d.
	Metrics Period `yaml:"metrics"`
}

// Minimum retention periods (SPEC-0012 3.3).
const (
	MinEventsRetention  = 7 * 24 * time.Hour
	MinAuditRetention   = 30 * 24 * time.Hour
	MinMetricsRetention = 24 * time.Hour
	MaxMetricsRetention = 400 * 24 * time.Hour
)

// Period is a duration written in days ("90d") or as a Go duration
// ("2160h") in the configuration file.
type Period time.Duration

// D returns the value as a time.Duration.
func (p Period) D() time.Duration { return time.Duration(p) }

// String writes whole days as "Nd", anything else as a Go duration.
func (p Period) String() string {
	d := time.Duration(p)
	if d > 0 && d%(24*time.Hour) == 0 {
		return fmt.Sprintf("%dd", d/(24*time.Hour))
	}
	return d.String()
}

// MarshalText implements encoding.TextMarshaler.
func (p Period) MarshalText() ([]byte, error) { return []byte(p.String()), nil }

// UnmarshalText implements encoding.TextUnmarshaler.
func (p *Period) UnmarshalText(b []byte) error {
	s := strings.TrimSpace(string(b))
	if days, ok := strings.CutSuffix(s, "d"); ok {
		var n int64
		if _, err := fmt.Sscanf(days, "%d", &n); err != nil || fmt.Sprint(n) != days || n < 0 {
			return fmt.Errorf("invalid period %q: use a number of days like 90d", s)
		}
		*p = Period(time.Duration(n) * 24 * time.Hour)
		return nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return fmt.Errorf("invalid period %q: use a number of days like 90d", s)
	}
	*p = Period(d)
	return nil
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

// TLSConfig is the panel's own HTTPS (SPEC-0013 C1): either certificate
// files or ACME, never both. Neither: plain HTTP.
type TLSConfig struct {
	// CertFile and KeyFile are PEM files (absolute paths): the
	// certificate chain and its private key. They are read again when
	// they change, without a restart.
	CertFile string `yaml:"cert_file"`
	KeyFile  string `yaml:"key_file"`
	// ACME obtains and renews the certificate from an ACME CA (default
	// Let's Encrypt) with the TLS-ALPN-01 challenge.
	ACME *ACMEConfig `yaml:"acme"`
}

// ACMEConfig configures automatic certificates.
type ACMEConfig struct {
	// Domains the certificate covers (at least one; no wildcards). The
	// CA connects to port 443 of each to validate it.
	Domains []string `yaml:"domains"`
	// Email is the account's contact address (optional).
	Email string `yaml:"email"`
	// DirectoryURL is the CA's ACME directory (default Let's Encrypt;
	// https, or http to a loopback address for a local test CA).
	DirectoryURL string `yaml:"directory_url"`
}

// LetsEncryptURL is the default ACME directory.
const LetsEncryptURL = "https://acme-v02.api.letsencrypt.org/directory"

// Enabled reports whether the panel serves HTTPS itself.
func (t TLSConfig) Enabled() bool { return t.CertFile != "" || t.KeyFile != "" || t.ACME != nil }

// ACMEDir is ELYSIAN_HOME/acme: the ACME account key and the obtained
// certificate (directory 0700, files 0600).
func (c Config) ACMEDir() string { return filepath.Join(c.Home, "acme") }

// HTTPConfig tunes the HTTP server.
type HTTPConfig struct {
	// SecureCookies adds the Secure flag to cookies (and the panel sends
	// HSTS); enable it when the panel is reached through a
	// TLS-terminating proxy. With the panel's own TLS both are always on.
	SecureCookies bool `yaml:"secure_cookies"`
	// AllowPlainPublic lets the panel listen on a non-loopback address
	// without its own TLS (SPEC-0013 C2): only for a TLS proxy in front
	// of it on another machine. Without it such a listen address refuses
	// to start.
	AllowPlainPublic bool `yaml:"allow_plain_public"`
	// TrustedProxies lists proxy addresses or CIDRs whose
	// X-Forwarded-For header is believed. Empty means the TCP peer is
	// always the client.
	TrustedProxies []string `yaml:"trusted_proxies"`
	// Allowlist lists the client addresses or CIDRs that may reach the
	// panel over TCP (SPEC-0013 C5); the client address is resolved as
	// for rate limits (TrustedProxies). Empty: everyone. The local socket
	// is never subject to it.
	Allowlist []string `yaml:"allowlist"`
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
	// Limits are the panel's own protection against floods (SPEC-0013
	// 3.1); they hold whether or not anything sits in front of the panel.
	Limits LimitsConfig `yaml:"limits"`
}

// LimitsConfig bounds what clients can make the panel do (SPEC-0013 A1-A3).
// The defaults protect a fresh instance; raising a value only loosens the
// protection, at the cost written next to it.
type LimitsConfig struct {
	// LoginRate and LoginBurst: password checks (login, changing one's
	// own password) per second and burst for one client address (default
	// 2 and 10). Beyond them: 429. Raising them lets one address guess
	// faster.
	LoginRate  float64 `yaml:"login_rate"`
	LoginBurst int     `yaml:"login_burst"`
	// LoginGlobalRate: password checks per second for all addresses
	// together (default 10; addresses that logged in successfully before
	// are not counted against it). Raising it lets many addresses together
	// spend more CPU on argon2.
	LoginGlobalRate float64 `yaml:"login_global_rate"`
	// LoginConcurrency: password checks running at the same time (0, the
	// default: half the CPU cores, at least 1). Beyond it: 429 at once,
	// no queue. Each check takes about 19 MiB and one core for tens of
	// milliseconds.
	LoginConcurrency int `yaml:"login_concurrency"`
	// Unauthenticated: requests without valid credentials in progress at
	// the same time, all clients together (default 32); beyond it: 503.
	// Requests with a valid session or token are never counted.
	Unauthenticated int `yaml:"unauthenticated"`
	// UnauthenticatedPerAddress: how many of those one client address may
	// hold (default 4); beyond it: 429. Addresses that logged in
	// successfully before are not counted against Unauthenticated, only
	// against this. Raising it lets one address take more of the shared
	// places.
	UnauthenticatedPerAddress int `yaml:"unauthenticated_per_address"`
	// UnauthenticatedReadTimeout: how long a request without valid
	// credentials may take to send its body (default 5s); a slow sender
	// loses its place then. Raising it lets slow clients hold places
	// longer.
	UnauthenticatedReadTimeout core.Duration `yaml:"unauthenticated_read_timeout"`
	// StreamsPerPrincipal and StreamsTotal: open event streams and log
	// follows (default 8 per principal, 64 in all); beyond them: 429.
	// Each stream holds a connection, a goroutine and a buffer.
	StreamsPerPrincipal int `yaml:"streams_per_principal"`
	StreamsTotal        int `yaml:"streams_total"`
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
			ReadHeaderTimeout: core.Duration(5 * time.Second), ReadTimeout: core.Duration(30 * time.Second),
			WriteTimeout: core.Duration(60 * time.Second), IdleTimeout: core.Duration(120 * time.Second),
			Heartbeat: core.Duration(15 * time.Second),
			Limits: LimitsConfig{LoginRate: 2, LoginBurst: 10, LoginGlobalRate: 10, Unauthenticated: 32,
				UnauthenticatedPerAddress: 4, UnauthenticatedReadTimeout: core.Duration(5 * time.Second),
				StreamsPerPrincipal: 8, StreamsTotal: 64},
		},
		Auth:   AuthConfig{SessionTTL: core.Duration(24 * time.Hour)},
		Policy: PolicyConfig{AccessPath: string(core.AccessPathConfirm), AccessPathRecoveryTimeout: core.Duration(30 * time.Second)},
		Stats:  StatsConfig{Interval: core.Duration(10 * time.Second), Keep: 360},
		Approvals: ApprovalsConfig{Expiry: core.Duration(core.DefaultApprovalExpiry),
			NightExpiry: core.Duration(core.DefaultNightApprovalExpiry)},
		Host:           HostConfig{Interval: core.Duration(5 * time.Second)},
		Retention:      RetentionConfig{Events: Period(90 * 24 * time.Hour), Audit: Period(400 * 24 * time.Hour), Metrics: Period(30 * 24 * time.Hour)},
		MemoryLimitMiB: DefaultMemoryLimitMiB,
	}
}

// Getenv looks up an environment variable.
type Getenv func(string) string

// EnvPrefix is the prefix of the manager's environment variables
// (ELYSIAN_HOME, ELYSIAN_LISTEN, ...). LegacyEnvPrefixes are the prefixes they
// had before the project was renamed, newest first: HEARTH_ (SPEC-0016) and
// OPS_ (SPEC-0011). The old names still work until the next major version.
const EnvPrefix = "ELYSIAN_"

var LegacyEnvPrefixes = []string{"HEARTH_", "OPS_"}

// CompatEnv wraps getenv for the renames (SPEC-0011, SPEC-0016): a lookup of
// an ELYSIAN_* name that is unset (or empty) falls back to the same name with
// an old prefix, HEARTH_ before OPS_. The newest name that is set wins. The first time an
// old name is used, deprecated is called with the old and the new name
// (once per name; nil to stay silent). Other names pass through unchanged.
// The returned function is safe for concurrent use.
func CompatEnv(getenv Getenv, deprecated func(old, new string)) Getenv {
	var mu sync.Mutex
	warned := map[string]bool{}
	return func(name string) string {
		v := getenv(name)
		if v != "" || !strings.HasPrefix(name, EnvPrefix) {
			return v
		}
		var old string
		for _, p := range LegacyEnvPrefixes {
			old = p + strings.TrimPrefix(name, EnvPrefix)
			if v = getenv(old); v != "" {
				break
			}
		}
		if v == "" || deprecated == nil {
			return v
		}
		mu.Lock()
		first := !warned[old]
		warned[old] = true
		mu.Unlock()
		if first {
			deprecated(old, name)
		}
		return v
	}
}

// ResolveHome returns ELYSIAN_HOME, falling back to the directory that contains
// the running executable (the production layout keeps the binary inside
// its runtime directory).
func ResolveHome(getenv Getenv) (string, error) {
	if h := getenv("ELYSIAN_HOME"); h != "" {
		return filepath.Abs(h)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve ELYSIAN_HOME: %w", err)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", fmt.Errorf("resolve ELYSIAN_HOME: %w", err)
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
	if v := getenv("ELYSIAN_NODE"); v != "" {
		cfg.Node = v
	}
	if v := getenv("ELYSIAN_LISTEN"); v != "" {
		cfg.Listen = v
	}
	if v := getenv("ELYSIAN_LOG_LEVEL"); v != "" {
		cfg.LogLevel = v
	}
	if v := getenv("ELYSIAN_RECONCILE_INTERVAL"); v != "" {
		if err := cfg.Reconcile.Interval.UnmarshalText([]byte(v)); err != nil {
			return Config{}, fmt.Errorf("ELYSIAN_RECONCILE_INTERVAL: %w", err)
		}
	}
	return cfg, cfg.Validate()
}

// Validate checks the configuration.
func (c Config) Validate() error {
	v := &core.ValidationError{}
	if c.Home == "" || !filepath.IsAbs(c.Home) {
		v.Add("home", "ELYSIAN_HOME must be an absolute path")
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
	if _, err := c.AllowlistPrefixes(); err != nil {
		v.Add("http.allowlist", "%v", err)
	}
	c.validateTLS(v)
	if host, _, err := net.SplitHostPort(c.Listen); err == nil && !LoopbackHost(host) && !c.TLS.Enabled() && !c.HTTP.AllowPlainPublic {
		v.Add("listen", "%q is not a loopback address and TLS is off: passwords and session cookies would cross the network "+
			"in clear text. Turn on the panel's own TLS (tls.cert_file and tls.key_file, or tls.acme), or, when a TLS proxy "+
			"on another machine forwards to this address, set http.allow_plain_public: true", c.Listen)
	}
	if c.HTTP.MaxBodyBytes <= 0 || c.HTTP.RateLimit <= 0 || c.HTTP.RateBurst <= 0 {
		v.Add("http", "max_body_bytes, rate_limit and rate_burst must be positive")
	}
	if l := c.HTTP.Limits; l.LoginRate <= 0 || l.LoginBurst <= 0 || l.LoginGlobalRate <= 0 || l.Unauthenticated <= 0 ||
		l.UnauthenticatedPerAddress <= 0 || l.UnauthenticatedReadTimeout.D() <= 0 || l.StreamsPerPrincipal <= 0 || l.StreamsTotal <= 0 {
		v.Add("http.limits", "login_rate, login_burst, login_global_rate, unauthenticated, unauthenticated_per_address, "+
			"unauthenticated_read_timeout, streams_per_principal and streams_total must be positive")
	}
	if c.HTTP.Limits.LoginConcurrency < 0 {
		v.Add("http.limits.login_concurrency", "must not be negative (0: half the CPU cores)")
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
	if c.Retention.Events.D() < MinEventsRetention {
		v.Add("retention.events", "must be at least 7d")
	}
	if c.Retention.Audit.D() < MinAuditRetention {
		v.Add("retention.audit", "must be at least 30d")
	}
	if d := c.Retention.Metrics.D(); d < MinMetricsRetention || d > MaxMetricsRetention {
		v.Add("retention.metrics", "must be between 1d and 400d")
	}
	if c.MemoryLimitMiB < 64 {
		v.Add("memory_limit_mib", "must be at least 64")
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
	return parsePrefixes(c.HTTP.TrustedProxies)
}

// AllowlistPrefixes parses http.allowlist (addresses or CIDRs).
func (c Config) AllowlistPrefixes() ([]netip.Prefix, error) {
	return parsePrefixes(c.HTTP.Allowlist)
}

func parsePrefixes(list []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, s := range list {
		if p, err := netip.ParsePrefix(s); err == nil {
			if p.Addr().Is4In6() {
				// ::ffff:10.0.0.0/104 is 10.0.0.0/8: addresses are
				// compared unmapped.
				if p.Bits() < 96 {
					return nil, fmt.Errorf("%q: an IPv4-mapped prefix needs at least 96 bits", s)
				}
				p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
			}
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(s)
		if err != nil || a.Zone() != "" {
			return nil, fmt.Errorf("%q is neither an address nor a CIDR", s)
		}
		out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
	}
	return out, nil
}

// LoopbackHost reports whether a listen host only accepts connections
// from this machine: "localhost" or a loopback address. An empty host
// (all interfaces) is not.
func LoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	a, err := netip.ParseAddr(host)
	return err == nil && a.Unmap().IsLoopback()
}

// dnsName matches a host name a certificate can be issued for.
var dnsName = regexp.MustCompile(`^(?i)[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

func (c Config) validateTLS(v *core.ValidationError) {
	t := c.TLS
	if (t.CertFile == "") != (t.KeyFile == "") {
		v.Add("tls", "cert_file and key_file go together")
	}
	for _, f := range [][2]string{{"cert_file", t.CertFile}, {"key_file", t.KeyFile}} {
		if f[1] != "" && !filepath.IsAbs(f[1]) {
			v.Add("tls."+f[0], "must be an absolute path")
		}
	}
	if t.ACME == nil {
		return
	}
	if t.CertFile != "" || t.KeyFile != "" {
		v.Add("tls", "use either cert_file and key_file or acme, not both")
	}
	if len(t.ACME.Domains) == 0 {
		v.Add("tls.acme.domains", "list at least one domain")
	}
	for i, d := range t.ACME.Domains {
		if _, err := netip.ParseAddr(d); err == nil || len(d) > 253 || !dnsName.MatchString(d) {
			v.Add(fmt.Sprintf("tls.acme.domains[%d]", i), "%q is not a domain name a certificate can be issued for (no wildcards, no addresses)", d)
		}
	}
	if e := t.ACME.Email; e != "" && (!strings.Contains(e, "@") || strings.ContainsAny(e, " \t\r\n,")) {
		v.Add("tls.acme.email", "%q is not an email address", e)
	}
	if u := t.ACME.DirectoryURL; u != "" && !validDirectoryURL(u) {
		v.Add("tls.acme.directory_url", "must be an https URL (http only to a loopback address)")
	}
}

func validDirectoryURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		return LoopbackHost(u.Hostname())
	}
	return false
}

// CLITokenPath is ELYSIAN_HOME/cli-token: the local CLI's API token (0600).
func (c Config) CLITokenPath() string { return filepath.Join(c.Home, "cli-token") }

// HTTPAddrPath is ELYSIAN_HOME/run/http.addr: the address the running manager
// listens on, written by elysian serve for local CLI clients.
func (c Config) HTTPAddrPath() string { return filepath.Join(c.RunDir(), "http.addr") }

// SocketPath is ELYSIAN_HOME/run/elysian.sock: the local channel (mode 0600),
// where processes of the manager's own user are the local admin
// (SPEC-0005 3.3).
func (c Config) SocketPath() string { return filepath.Join(c.RunDir(), "elysian.sock") }

// HearthSocketPath is ELYSIAN_HOME/run/hearth.sock, the name of the local
// channel before the rename to Elysian (SPEC-0016); clients still try it,
// like LegacySocketPath.
func (c Config) HearthSocketPath() string { return filepath.Join(c.RunDir(), "hearth.sock") }

// LegacySocketPath is ELYSIAN_HOME/run/ops.sock, the name of the local
// channel before the rename to Hearth (SPEC-0011). The manager no longer listens
// there; clients still try it so that a manager from before the rename
// can be reached during the migration.
func (c Config) LegacySocketPath() string { return filepath.Join(c.RunDir(), "ops.sock") }

// ClientSocket returns the local channel a client should dial: SocketPath
// when a socket exists there, else HearthSocketPath, else LegacySocketPath
// (the first that is a socket), else "".
func (c Config) ClientSocket() string {
	for _, p := range []string{c.SocketPath(), c.HearthSocketPath(), c.LegacySocketPath()} {
		if fi, err := os.Stat(p); err == nil && fi.Mode()&os.ModeSocket != 0 {
			return p
		}
	}
	return ""
}

// ProviderEnabled reports whether a provider kind is enabled.
func (c Config) ProviderEnabled(kind string) bool {
	p, ok := c.Providers[kind]
	return !ok || p.Enabled == nil || *p.Enabled
}

// UnitsDir is ELYSIAN_HOME/units.d.
func (c Config) UnitsDir() string { return filepath.Join(c.Home, "units.d") }

// GroupsDir is ELYSIAN_HOME/groups.d.
func (c Config) GroupsDir() string { return filepath.Join(c.Home, "groups.d") }

// DatabasePath is ELYSIAN_HOME/data/ops.db.
func (c Config) DatabasePath() string { return filepath.Join(c.Home, "data", "ops.db") }

// LogsDir is ELYSIAN_HOME/logs.
func (c Config) LogsDir() string { return filepath.Join(c.Home, "logs") }

// RunDir is ELYSIAN_HOME/run (process run state, the manager lock).
func (c Config) RunDir() string { return filepath.Join(c.Home, "run") }

// SecretsPath is ELYSIAN_HOME/secrets.yaml.
func (c Config) SecretsPath() string { return filepath.Join(c.Home, "secrets.yaml") }
