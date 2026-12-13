package config

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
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
	// SPEC-0013: a fresh instance is protected without any setting.
	want := LimitsConfig{LoginRate: 2, LoginBurst: 10, LoginGlobalRate: 10, Unauthenticated: 32, UnauthenticatedPerAddress: 4,
		UnauthenticatedReadTimeout: core.Duration(5 * time.Second), StreamsPerPrincipal: 8, StreamsTotal: 64}
	if c.HTTP.Limits != want || c.HTTP.ReadHeaderTimeout.D() != 5*time.Second {
		t.Fatalf("limits %+v, want %+v", c.HTTP.Limits, want)
	}
	if c.MemoryLimitMiB != 256 {
		t.Fatalf("memory limit %d MiB, want 256", c.MemoryLimitMiB)
	}
}

func TestFileAndEnvOverrides(t *testing.T) {
	home := t.TempDir()
	content := "node: box1\nlisten: 127.0.0.1:7791\nreconcile: {interval: 5s}\nproviders: {docker: {enabled: false}}\n"
	if err := os.WriteFile(filepath.Join(home, FileName), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(home, env(map[string]string{"ELYSIAN_LISTEN": "127.0.0.1:7792", "ELYSIAN_LOG_LEVEL": "debug"}))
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
		"short events":        "retention: {events: 6d}\n",
		"short audit":         "retention: {audit: 719h}\n",
		"bad period":          "retention: {events: 3w}\n",
		"negative period":     "retention: {audit: -40d}\n",
		"zero login rate":     "http: {limits: {login_rate: 0}}\n",
		"zero streams":        "http: {limits: {streams_total: 0}}\n",
		"negative login cpus": "http: {limits: {login_concurrency: -1}}\n",
		"zero per address":    "http: {limits: {unauthenticated_per_address: 0}}\n",
		"zero unauth read":    "http: {limits: {unauthenticated_read_timeout: 0s}}\n",
		"tiny memory limit":   "memory_limit_mib: 32\n",
		// SPEC-0013 C1, C2, C5.
		"plain public":         "listen: 0.0.0.0:7778\n",
		"plain all interfaces": "listen: \":7778\"\n",
		"plain lan address":    "listen: 192.168.1.5:7778\n",
		"plain host name":      "listen: panel.example.com:7778\n",
		"cert without key":     "tls: {cert_file: /etc/elysian/cert.pem}\n",
		"relative cert":        "tls: {cert_file: cert.pem, key_file: /k.pem}\n",
		"files and acme":       "tls: {cert_file: /c.pem, key_file: /k.pem, acme: {domains: [a.example.com]}}\n",
		"acme no domains":      "tls: {acme: {email: a@example.com}}\n",
		"acme wildcard":        "tls: {acme: {domains: [\"*.example.com\"]}}\n",
		"acme address":         "tls: {acme: {domains: [203.0.113.5]}}\n",
		"acme bare name":       "tls: {acme: {domains: [localhost]}}\n",
		"acme bad email":       "tls: {acme: {domains: [a.example.com], email: nobody}}\n",
		"acme plain directory": "tls: {acme: {domains: [a.example.com], directory_url: \"http://ca.example.com/dir\"}}\n",
		"bad allowlist":        "http: {allowlist: [203.0.113.0/24, office]}\n",
		"allowlist zone":       "http: {allowlist: [\"fe80::1%eth0\"]}\n",
	}
	for name, content := range cases {
		home := t.TempDir()
		_ = os.WriteFile(filepath.Join(home, FileName), []byte(content), 0o600)
		if _, err := Load(home, env(nil)); err == nil {
			t.Errorf("%s: loaded", name)
		}
	}
}

// TestListenTLSAndAllowlist: SPEC-0013 C1, C2, C5 settings that load.
func TestListenTLSAndAllowlist(t *testing.T) {
	ok := map[string]string{
		"loopback":            "listen: 127.0.0.1:7778\n",
		"loopback range":      "listen: 127.0.0.2:7778\n",
		"localhost":           "listen: localhost:7778\n",
		"ipv6 loopback":       "listen: \"[::1]:7778\"\n",
		"public with tls":     "listen: 0.0.0.0:443\ntls: {cert_file: /etc/elysian/cert.pem, key_file: /etc/elysian/key.pem}\n",
		"public with acme":    "listen: \":443\"\ntls: {acme: {domains: [panel.example.com, www.panel.example.com], email: me@example.com}}\n",
		"public plain opt-in": "listen: 0.0.0.0:7778\nhttp: {allow_plain_public: true}\n",
		"local test ca":       "tls: {acme: {domains: [panel.example.com], directory_url: \"http://127.0.0.1:14000/dir\"}}\n",
		"allowlist":           "http: {allowlist: [203.0.113.7, 198.51.100.0/24, \"2001:db8::/32\", \"::ffff:192.0.2.0/120\"]}\n",
	}
	for name, content := range ok {
		home := t.TempDir()
		_ = os.WriteFile(filepath.Join(home, FileName), []byte(content), 0o600)
		if _, err := Load(home, env(nil)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The listen address from the environment is checked as well, and the
	// message says what to do.
	_, err := Load(t.TempDir(), env(map[string]string{"ELYSIAN_LISTEN": "0.0.0.0:7778"}))
	if err == nil || !strings.Contains(err.Error(), "allow_plain_public") || !strings.Contains(err.Error(), "tls.cert_file") {
		t.Fatalf("plain public listen from the environment: %v", err)
	}
	home := t.TempDir()
	_ = os.WriteFile(filepath.Join(home, FileName), []byte("http: {allowlist: [203.0.113.7, \"::ffff:192.0.2.0/120\", \"2001:db8::1\"]}\n"), 0o600)
	c, err := Load(home, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := c.AllowlistPrefixes()
	if len(got) != 3 || got[0].String() != "203.0.113.7/32" || got[1].String() != "192.0.2.0/24" || got[2].String() != "2001:db8::1/128" {
		t.Fatalf("allowlist %v", got)
	}
	if c.TLS.Enabled() || Default(home).HTTP.Allowlist != nil || Default(home).HTTP.AllowPlainPublic {
		t.Fatal("TLS, the allowlist or plain public listening on by default")
	}
	_ = os.WriteFile(filepath.Join(home, FileName), []byte("http: {allowlist: [office]}\n"), 0o600)
	if _, err := Load(home, env(nil)); err == nil || !strings.Contains(err.Error(), `"office"`) {
		t.Fatalf("invalid allowlist entry not named: %v", err)
	}
}

func TestResolveHome(t *testing.T) {
	h, err := ResolveHome(env(map[string]string{"ELYSIAN_HOME": "relative/dir"}))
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

// TestCompatEnv: the pre-rename OPS_* names still work (SPEC-0011);
// ELYSIAN_* wins when both are set; the deprecation is reported once per
// name.
func TestCompatEnv(t *testing.T) {
	home := t.TempDir()
	var warned []string
	get := CompatEnv(env(map[string]string{"OPS_HOME": home, "OPS_LISTEN": "127.0.0.1:7793",
		"ELYSIAN_LOG_LEVEL": "debug", "OPS_LOG_LEVEL": "error", "PATH": "/bin"}),
		func(old, new string) { warned = append(warned, old+">"+new) })

	h, err := ResolveHome(get)
	if err != nil || h != home {
		t.Fatalf("ResolveHome with only OPS_HOME: %q %v", h, err)
	}
	c, err := Load(h, get)
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != "127.0.0.1:7793" || c.LogLevel != "debug" {
		t.Fatalf("listen %q (from OPS_LISTEN), log level %q (ELYSIAN_LOG_LEVEL wins)", c.Listen, c.LogLevel)
	}
	if _, err := ResolveHome(get); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(warned, ","); got != "OPS_HOME>ELYSIAN_HOME,OPS_LISTEN>ELYSIAN_LISTEN" {
		t.Fatalf("deprecations %q", got)
	}
	if get("PATH") != "/bin" || get("OPS_LISTEN") != "127.0.0.1:7793" || get("ELYSIAN_NODE") != "" {
		t.Fatal("other names must pass through")
	}

	// SPEC-0016: HEARTH_* works too and wins over OPS_*; ELYSIAN_* wins over both.
	if CompatEnv(env(map[string]string{"HEARTH_HOME": "/hearth", "OPS_HOME": "/old"}), nil)("ELYSIAN_HOME") != "/hearth" {
		t.Fatal("HEARTH_HOME does not win over OPS_HOME")
	}
	if CompatEnv(env(map[string]string{"ELYSIAN_HOME": "/new", "HEARTH_HOME": "/hearth"}), nil)("ELYSIAN_HOME") != "/new" {
		t.Fatal("ELYSIAN_HOME does not win over HEARTH_HOME")
	}
	both := CompatEnv(env(map[string]string{"ELYSIAN_HOME": "/new", "OPS_HOME": "/old"}),
		func(old, new string) { t.Errorf("deprecation %s with both set", old) })
	if h, err := ResolveHome(both); err != nil || h != "/new" {
		t.Fatalf("ELYSIAN_HOME must win: %q %v", h, err)
	}
	if CompatEnv(env(map[string]string{"OPS_HOME": "/old"}), nil)("ELYSIAN_HOME") != "/old" {
		t.Fatal("nil deprecated callback")
	}
}

// TestClientSocket: clients prefer run/elysian.sock and fall back to
// run/ops.sock, the name before SPEC-0011.
func TestClientSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "sock") // short: unix socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	c := Config{Home: dir}
	if err := os.MkdirAll(c.RunDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := c.ClientSocket(); got != "" {
		t.Fatalf("no socket: %q", got)
	}
	if err := os.WriteFile(c.SocketPath(), nil, 0o600); err != nil { // a plain file is not a socket
		t.Fatal(err)
	}
	if got := c.ClientSocket(); got != "" {
		t.Fatalf("plain file: %q", got)
	}
	_ = os.Remove(c.SocketPath())
	listen := func(p string) {
		ln, err := net.Listen("unix", p)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
	}
	listen(c.LegacySocketPath())
	if got := c.ClientSocket(); got != c.LegacySocketPath() || filepath.Base(got) != "ops.sock" {
		t.Fatalf("only the old socket: %q", got)
	}
	listen(c.HearthSocketPath())
	if got := c.ClientSocket(); got != c.HearthSocketPath() || filepath.Base(got) != "hearth.sock" {
		t.Fatalf("hearth.sock before ops.sock: %q", got)
	}
	listen(c.SocketPath())
	if got := c.ClientSocket(); got != c.SocketPath() || filepath.Base(got) != "elysian.sock" {
		t.Fatalf("both sockets: %q", got)
	}
}

// TestRetention: defaults 90d and 400d; days or Go durations; the minimums
// (SPEC-0012 3.3).
func TestRetention(t *testing.T) {
	home := t.TempDir()
	if d := Default(home).Retention; d.Events.String() != "90d" || d.Audit.String() != "400d" {
		t.Fatalf("defaults %v %v", d.Events, d.Audit)
	}
	_ = os.WriteFile(filepath.Join(home, FileName), []byte("retention:\n  events: 7d\n  audit: 720h\n"), 0o600)
	c, err := Load(home, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Retention.Events.D() != 7*24*time.Hour || c.Retention.Audit.String() != "30d" {
		t.Fatalf("retention %v %v", c.Retention.Events, c.Retention.Audit)
	}
	// retention.metrics (SPEC-0019): 30d by default, from 1d to 400d.
	if c.Retention.Metrics.String() != "30d" {
		t.Fatalf("metrics default %v", c.Retention.Metrics)
	}
	for v, ok := range map[string]bool{"1d": true, "400d": true, "12h": false, "401d": false} {
		_ = os.WriteFile(filepath.Join(home, FileName), []byte("retention:\n  metrics: "+v+"\n"), 0o600)
		if _, err := Load(home, env(nil)); (err == nil) != ok {
			t.Errorf("retention.metrics %s: %v", v, err)
		}
	}
}
