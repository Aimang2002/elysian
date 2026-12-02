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
	if c.ProviderEnabled("docker") || !c.ProviderEnabled("process") || !c.ProviderEnabled("systemd") {
		t.Fatal("provider switch")
	}
	sd := "providers:\n  systemd:\n    user_bus: unix:path=/tmp/u.sock\n    system_bus: unix:path=/tmp/s.sock\n    journalctl: /opt/journalctl\n    cgroup_root: /tmp/cg\n"
	if err := os.WriteFile(filepath.Join(home, FileName), []byte(sd), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err = Load(home, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if p := c.Provider("systemd"); p.UserBus != "unix:path=/tmp/u.sock" || p.SystemBus != "unix:path=/tmp/s.sock" || p.Journalctl != "/opt/journalctl" || p.CgroupRoot != "/tmp/cg" {
		t.Fatalf("systemd config %+v", p)
	}
}

func TestInvalid(t *testing.T) {
	cases := map[string]string{
		"unknown field":       "lsiten: x\n",
		"bad level":           "log_level: loud\n",
		"bad node":            "node: Bad Node\n",
		"bad listen":          "listen: nope\n",
		"bad interval":        "reconcile: {interval: 10ms}\n",
		"bad proxy":           "http: {trusted_proxies: [nope]}\n",
		"relative journalctl": "providers: {systemd: {journalctl: bin/journalctl}}\n",
		"relative cgroups":    "providers: {systemd: {cgroup_root: sys/fs/cgroup}}\n",
		"tcp bus":             "providers: {systemd: {user_bus: \"tcp:host=x,port=1\"}}\n",
		"relative proc root":  "host: {proc_root: testdata/proc}\n",
		"relative nvidia":     "host: {nvidia_smi: nvidia-smi}\n",
		"host interval":       "host: {interval: 100ms}\n",
		"bad net pattern":     "host: {net_exclude: [\"[\"]}\n",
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

func TestHostConfig(t *testing.T) {
	home := t.TempDir()
	content := "host:\n  proc_root: /srv/fx/proc\n  sys_root: /srv/fx/sys\n  nvidia_smi: /srv/fx/nvidia-smi\n  net_exclude: [lo, \"tap*\"]\n"
	_ = os.WriteFile(filepath.Join(home, FileName), []byte(content), 0o600)
	c, err := Load(home, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Host.ProcRoot != "/srv/fx/proc" || c.Host.NvidiaSMI != "/srv/fx/nvidia-smi" || len(c.Host.NetExclude) != 2 || c.Host.Interval.D().Seconds() != 5 {
		t.Fatalf("host %+v", c.Host)
	}
	if d := Default(home).Host; d.ProcRoot != "" || d.NvidiaSMI != "" || d.NetExclude != nil {
		t.Fatalf("defaults read the real machine and look nvidia-smi up on the PATH: %+v", d)
	}
}
