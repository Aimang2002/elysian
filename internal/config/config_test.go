package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func env(m map[string]string) Getenv { return func(k string) string { return m[k] } }

func TestDefaults(t *testing.T) {
	home := t.TempDir()
	c, err := Load(home, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Node != "local" || c.Listen != DefaultListen || c.Reconcile.Interval.D() != 30*time.Second {
		t.Fatalf("defaults %+v", c)
	}
	if c.UnitsDir() != filepath.Join(home, "units.d") || c.DatabasePath() != filepath.Join(home, "data", "ops.db") ||
		c.RunDir() != filepath.Join(home, "run") || c.LogsDir() != filepath.Join(home, "logs") {
		t.Fatal("paths not derived from home")
	}
	if !c.ProviderEnabled("process") {
		t.Fatal("process should be enabled by default")
	}
}

func TestFileAndEnvOverrides(t *testing.T) {
	home := t.TempDir()
	content := "node: box1\nlisten: 127.0.0.1:7791\nreconcile: {interval: 5s}\nproviders: {docker: {enabled: false}}\n"
	if err := os.WriteFile(filepath.Join(home, FileName), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(home, env(map[string]string{"OPS_LISTEN": "127.0.0.1:7792", "OPS_LOG_LEVEL": "debug"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Node != "box1" || c.Listen != "127.0.0.1:7792" || c.LogLevel != "debug" || c.Reconcile.Interval.D() != 5*time.Second {
		t.Fatalf("got %+v", c)
	}
	if c.ProviderEnabled("docker") || !c.ProviderEnabled("process") {
		t.Fatal("provider switch")
	}
}

func TestInvalid(t *testing.T) {
	cases := map[string]string{
		"unknown field": "lsiten: x\n",
		"bad level":     "log_level: loud\n",
		"bad node":      "node: Bad Node\n",
		"bad listen":    "listen: nope\n",
		"bad interval":  "reconcile: {interval: 10ms}\n",
		"bad proxy":     "http: {trusted_proxies: [nope]}\n",
	}
	for name, content := range cases {
		home := t.TempDir()
		_ = os.WriteFile(filepath.Join(home, FileName), []byte(content), 0o600)
		if _, err := Load(home, env(nil)); err == nil {
			t.Errorf("%s: loaded", name)
		}
	}
}

func TestResolveHome(t *testing.T) {
	h, err := ResolveHome(env(map[string]string{"OPS_HOME": "relative/dir"}))
	if err != nil || !filepath.IsAbs(h) {
		t.Fatalf("%s %v", h, err)
	}
	h, err = ResolveHome(env(nil))
	if err != nil || h == "" {
		t.Fatalf("%s %v", h, err)
	}
}
