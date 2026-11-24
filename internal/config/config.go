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
	"os"
	"path/filepath"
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
	Logs      LogsConfig                `yaml:"logs"`
}

// ProviderConfig switches one provider.
type ProviderConfig struct {
	Enabled *bool `yaml:"enabled"`
}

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

// BootConfig tunes boot session tracking.
type BootConfig struct {
	// SettleTimeout ends a boot session even if some enabled units never
	// became ready.
	SettleTimeout core.Duration `yaml:"settle_timeout"`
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
		Boot: BootConfig{SettleTimeout: core.Duration(5 * time.Minute)},
		Logs: LogsConfig{RotateCheck: core.Duration(10 * time.Second)},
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
	if c.Logs.RotateCheck.D() <= 0 {
		v.Add("logs.rotate_check", "must be positive")
	}
	return v.Err()
}

// ProviderEnabled reports whether a provider kind is enabled.
func (c Config) ProviderEnabled(kind string) bool {
	p, ok := c.Providers[kind]
	return !ok || p.Enabled == nil || *p.Enabled
}

// UnitsDir is OPS_HOME/units.d.
func (c Config) UnitsDir() string { return filepath.Join(c.Home, "units.d") }

// DatabasePath is OPS_HOME/data/ops.db.
func (c Config) DatabasePath() string { return filepath.Join(c.Home, "data", "ops.db") }

// LogsDir is OPS_HOME/logs.
func (c Config) LogsDir() string { return filepath.Join(c.Home, "logs") }

// RunDir is OPS_HOME/run (process run state, the manager lock).
func (c Config) RunDir() string { return filepath.Join(c.Home, "run") }

// SecretsPath is OPS_HOME/secrets.yaml.
func (c Config) SecretsPath() string { return filepath.Join(c.Home, "secrets.yaml") }
