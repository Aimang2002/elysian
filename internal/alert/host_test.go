package alert

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/host"
	"github.com/Aimang2002/operations/internal/registry"
)

// fakeHost is a host sampler the tests set directly.
type fakeHost struct {
	mu    sync.Mutex
	snap  host.Snapshot
	cpu   float64
	cpuOK bool
	tops  map[host.TopBy]host.Top
}

func f64(v float64) *float64 { return &v }
func intp(v int) *int        { return &v }

// newFakeHost is a 16 GiB machine with 50% available memory, no GPU and
// no battery.
func newFakeHost() *fakeHost {
	return &fakeHost{snap: host.Snapshot{Supported: true, Time: time.Now(),
		Memory: &host.Memory{TotalBytes: 16 << 30, AvailableBytes: 8 << 30, UsedBytes: 8 << 30},
		Power:  host.Power{Batteries: []host.Battery{}}, GPUs: []host.GPU{}}, tops: map[host.TopBy]host.Top{}}
}

func (f *fakeHost) Snapshot() host.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap
}

func (f *fakeHost) CPUMean(time.Duration) (float64, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cpu, f.cpuOK
}

func (f *fakeHost) TopUsage(by host.TopBy, limit int) host.Top {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.tops[by]
	if limit > 0 && len(t.Items) > limit {
		t.Items = t.Items[:limit]
	}
	return t
}

func (f *fakeHost) set(mod func(s *host.Snapshot)) {
	f.mu.Lock()
	mod(&f.snap)
	f.mu.Unlock()
}

func hostHarness(t *testing.T, fh *fakeHost) *harness {
	return newHarness(t, harnessOpts{mod: func(o *Options) { o.Host = fh }})
}

func activeOf(h *harness, rule string) []core.Alert {
	var out []core.Alert
	for _, a := range h.active() {
		if a.RuleID == rule {
			out = append(out, a)
		}
	}
	return out
}

func ruleView(h *harness, name string) core.AlertRule {
	for _, r := range h.m.Rules().Items {
		if r.ID == name {
			return r
		}
	}
	h.t.Fatalf("rule %s not listed", name)
	return core.AlertRule{}
}

func TestHostMemoryLow(t *testing.T) {
	fh := newFakeHost()
	fh.tops[host.TopMem] = host.Top{By: host.TopMem, Unit: host.UnitBytes, Total: f64(15 << 30),
		Items: []host.TopItem{{Unit: "local/process/gpt-sovits", Value: 6 << 30}, {Unit: "local/docker/napcat", Value: 2 << 30},
			{Unit: "local/systemd/x", Value: 1 << 30}, {Unit: "local/process/y", Value: 1 << 29}}, Other: 5 << 30}
	h := hostHarness(t, fh)
	h.units.set("gpt-sovits", true, func(v *registry.View) { v.Unit.Metadata.Title = "GPT-SoVITS" })
	if r := ruleView(h, RuleHostMemoryLow); r.NotApplicable != "" || r.For.D() != 5*time.Minute || r.Severity != core.SeverityWarning {
		t.Fatalf("rule %+v", r)
	}
	h.resync()
	if n := len(activeOf(h, RuleHostMemoryLow)); n != 0 {
		t.Fatal("50% available is fine")
	}
	fh.set(func(s *host.Snapshot) { s.Memory.AvailableBytes = 16 << 30 * 8 / 100 }) // 8%
	h.resync()
	h.advance(4 * time.Minute)
	if a := activeOf(h, RuleHostMemoryLow); len(a) != 1 || a[0].State != core.AlertPending {
		t.Fatalf("must hold 5 minutes: %+v", a)
	}
	h.advance(time.Minute)
	a := activeOf(h, RuleHostMemoryLow)
	if len(a) != 1 || a[0].State != core.AlertFiring || a[0].Severity != core.SeverityWarning || a[0].Target != "memory" ||
		!strings.Contains(a[0].Summary, "可用内存只剩 8%（阈值 10%）") {
		t.Fatalf("8%%: %+v", a)
	}
	h.advance(10 * time.Second)
	text := qqText(t, h.recv.wait(t, 1)[0])
	for _, want := range []string{"🟠 warning · 内存 · 内存不足", "https://ops.example.test/resources", "占用内存最多：",
		"· GPT-SoVITS 6.0 GiB", "· napcat 2.0 GiB", "· x 1.0 GiB", "· 其它（未托管）5.0 GiB"} {
		if !strings.Contains(text, want) {
			t.Fatalf("message lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "· y ") {
		t.Fatalf("only the top three:\n%s", text)
	}
	fh.set(func(s *host.Snapshot) { s.Memory.AvailableBytes = 16 << 30 * 4 / 100 }) // 4%
	h.resync()
	if a := activeOf(h, RuleHostMemoryLow); a[0].Severity != core.SeverityCritical {
		t.Fatalf("4%% is critical: %+v", a)
	}
	fh.set(func(s *host.Snapshot) { s.Memory.AvailableBytes = 6 << 30 })
	h.resync()
	if n := len(activeOf(h, RuleHostMemoryLow)); n != 0 {
		t.Fatal("recovered")
	}
}

func TestHostCPUSaturated(t *testing.T) {
	fh := newFakeHost()
	h := hostHarness(t, fh)
	fh.mu.Lock()
	fh.cpu, fh.cpuOK = 97, true
	fh.mu.Unlock()
	h.resync()
	h.advance(9 * time.Minute)
	if a := activeOf(h, RuleHostCPUSaturated); len(a) != 1 || a[0].State != core.AlertPending {
		t.Fatalf("must hold 10 minutes: %+v", a)
	}
	h.advance(time.Minute)
	a := activeOf(h, RuleHostCPUSaturated)
	if len(a) != 1 || a[0].State != core.AlertFiring || !strings.Contains(a[0].Summary, "CPU 使用率 97%") {
		t.Fatalf("97%%: %+v", a)
	}
	fh.mu.Lock()
	fh.cpu = 95 // not above the threshold
	fh.mu.Unlock()
	h.resync()
	if n := len(activeOf(h, RuleHostCPUSaturated)); n != 0 {
		t.Fatal("recovered")
	}
}

func TestGPUOverheat(t *testing.T) {
	fh := newFakeHost()
	h := hostHarness(t, fh)
	if r := ruleView(h, RuleGPUOverheat); r.NotApplicable != NotApplicableNoGPU {
		t.Fatalf("no GPU: %+v", r)
	}
	// Only Intel integrated graphics: still not applicable.
	fh.set(func(s *host.Snapshot) {
		s.GPUDetected = true
		s.GPUs = []host.GPU{{ID: "card1", Vendor: "intel", Name: "Intel 0x1912 (i915)", State: host.GPUNoMetrics}}
	})
	if r := ruleView(h, RuleGPUOverheat); r.NotApplicable != NotApplicableNoGPUMetrics {
		t.Fatalf("intel only: %+v", r)
	}
	fh.set(func(s *host.Snapshot) {
		s.GPUs = append(s.GPUs,
			host.GPU{ID: "nvidia0", Vendor: "nvidia", Name: "NVIDIA GeForce GTX 1050", State: host.GPUOK, TemperatureCelsius: f64(88)},
			host.GPU{ID: "nvidia1", Vendor: "nvidia", Name: "NVIDIA GeForce RTX 3090", State: host.GPUOK, TemperatureCelsius: f64(70)})
	})
	if r := ruleView(h, RuleGPUOverheat); r.NotApplicable != "" {
		t.Fatalf("with an NVIDIA card: %+v", r)
	}
	h.resync()
	h.advance(2 * time.Minute)
	a := activeOf(h, RuleGPUOverheat)
	if len(a) != 1 || a[0].Target != "nvidia0" || a[0].State != core.AlertFiring || a[0].Severity != core.SeverityWarning {
		t.Fatalf("88 °C on nvidia0 only: %+v", a)
	}
	// Each card on its own: nvidia1 heats up too, nvidia0 goes critical.
	fh.set(func(s *host.Snapshot) {
		s.GPUs[1].TemperatureCelsius = f64(93)
		s.GPUs[2].TemperatureCelsius = f64(86)
	})
	h.resync()
	a = activeOf(h, RuleGPUOverheat)
	if len(a) != 2 {
		t.Fatalf("two cards: %+v", a)
	}
	for _, x := range a {
		switch x.Target {
		case "nvidia0":
			if x.Severity != core.SeverityCritical || x.State != core.AlertFiring {
				t.Fatalf("nvidia0 93 °C: %+v", x)
			}
		case "nvidia1":
			if x.State != core.AlertPending {
				t.Fatalf("nvidia1 has its own 2 minutes: %+v", x)
			}
		}
	}
	// A card in driver_error has no temperature: its alert resolves, the
	// rule still applies.
	fh.set(func(s *host.Snapshot) {
		s.GPUs[1] = host.GPU{ID: "nvidia0", Vendor: "nvidia", Name: "NVIDIA GeForce GTX 1050", State: host.GPUDriverError, Message: "NVIDIA-SMI has failed"}
		s.GPUs[2].TemperatureCelsius = f64(60)
	})
	h.resync()
	if n := len(activeOf(h, RuleGPUOverheat)); n != 0 || ruleView(h, RuleGPUOverheat).NotApplicable != "" {
		t.Fatalf("driver error: %d active", n)
	}
}

func TestPowerOnBattery(t *testing.T) {
	fh := newFakeHost()
	h := hostHarness(t, fh)
	if r := ruleView(h, RulePowerOnBattery); r.NotApplicable != NotApplicableNoBattery || r.Severity != core.SeverityCritical {
		t.Fatalf("no battery: %+v", r)
	}
	h.resync()
	on := true
	fh.set(func(s *host.Snapshot) {
		s.Power = host.Power{ACOnline: &on, Batteries: []host.Battery{{Name: "BAT0", Status: "full", CapacityPercent: intp(100)}}}
	})
	if r := ruleView(h, RulePowerOnBattery); r.NotApplicable != "" {
		t.Fatalf("laptop: %+v", r)
	}
	h.resync()
	if n := len(activeOf(h, RulePowerOnBattery)); n != 0 {
		t.Fatal("on mains")
	}
	off := false
	secs := int64(2 * 3600)
	fh.set(func(s *host.Snapshot) {
		s.Power = host.Power{ACOnline: &off, Batteries: []host.Battery{{Name: "BAT0", Status: "discharging", CapacityPercent: intp(76), SecondsRemaining: &secs}}}
	})
	h.resync()
	h.advance(30 * time.Second)
	a := activeOf(h, RulePowerOnBattery)
	if len(a) != 1 || a[0].State != core.AlertFiring || a[0].Severity != core.SeverityCritical || a[0].ReasonCode != "on_battery" {
		t.Fatalf("on battery: %+v", a)
	}
	h.advance(10 * time.Second)
	reqs := h.recv.wait(t, 2) // critical: qq and bark
	text := qqText(t, byPrefix(reqs, "/qq/")[0])
	for _, want := range []string{"🔴 critical · 电源 · 断电（电池供电）", "交流电已断开，正在用电池供电（电量 76%）", "BAT0 预计还能用 2 小时"} {
		if !strings.Contains(text, want) {
			t.Fatalf("message lacks %q:\n%s", want, text)
		}
	}
	// The battery runs low: notified again, with 电量低.
	fh.set(func(s *host.Snapshot) { s.Power.Batteries[0].CapacityPercent = intp(18) })
	h.resync()
	h.advance(10 * time.Second)
	reqs = h.recv.wait(t, 4)
	text = qqText(t, byPrefix(reqs, "/qq/")[1])
	if !strings.Contains(text, "（加重）") || !strings.Contains(text, "电量低：剩余 18%") {
		t.Fatalf("low battery message:\n%s", text)
	}
	// Dropping further does not notify again by itself (reminders do).
	fh.set(func(s *host.Snapshot) { s.Power.Batteries[0].CapacityPercent = intp(17) })
	h.resync()
	h.advance(10 * time.Second)
	h.recv.stays(t, 4)
	// Mains back: resolved with a recovery notification.
	fh.set(func(s *host.Snapshot) { s.Power.ACOnline = &on; s.Power.Batteries[0].Status = "charging" })
	h.resync()
	if n := len(activeOf(h, RulePowerOnBattery)); n != 0 {
		t.Fatal("recovered")
	}
	h.advance(10 * time.Second)
	reqs = h.recv.wait(t, 6)
	if text := qqText(t, byPrefix(reqs, "/qq/")[2]); !strings.Contains(text, "✅ 已恢复 · 电源 · 断电（电池供电）") {
		t.Fatalf("recovery:\n%s", text)
	}
}

func TestHostRulesNotApplicableOffLinux(t *testing.T) {
	fh := newFakeHost()
	fh.set(func(s *host.Snapshot) { *s = host.Snapshot{Supported: false} })
	h := hostHarness(t, fh)
	for _, r := range []string{RuleHostMemoryLow, RuleHostCPUSaturated, RuleGPUOverheat, RulePowerOnBattery} {
		if v := ruleView(h, r); v.NotApplicable != NotApplicableUnsupported {
			t.Errorf("%s: %+v", r, v)
		}
	}
	h.resync()
	if n := len(h.active()); n != 0 {
		t.Fatalf("%d alerts", n)
	}
}

// The host rules are evaluated on every host.sample, not only at resync.
func TestHostRulesFollowSamples(t *testing.T) {
	fh := newFakeHost()
	h := hostHarness(t, fh)
	fh.set(func(s *host.Snapshot) { s.Memory.AvailableBytes = 1 << 29 }) // ~3%
	h.bus.PublishTransient(core.Event{Type: core.EventHostSample})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(activeOf(h, RuleHostMemoryLow)) == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("host.sample did not evaluate the host rules")
}

func TestHostThresholdsPersist(t *testing.T) {
	fh := newFakeHost()
	h := hostHarness(t, fh)
	r, err := h.m.PutRule(h.ctx, RuleHostMemoryLow, RuleOverride{Params: map[string]any{"warning_available_percent": 25.0}})
	if err != nil || r.Params["warning_available_percent"] != 25.0 {
		t.Fatalf("override: %+v %v", r, err)
	}
	data, err := os.ReadFile(filepath.Join(h.home, RulesDir, RuleHostMemoryLow+".yaml"))
	if err != nil || !strings.Contains(string(data), "warning_available_percent: 25") || strings.Contains(string(data), "critical_available_percent") {
		t.Fatalf("only the change is stored: %s %v", data, err)
	}
	bad := []struct {
		rule   string
		params map[string]any
	}{
		{RuleHostMemoryLow, map[string]any{"critical_available_percent": 30.0}}, // above warning
		{RuleHostCPUSaturated, map[string]any{"percent": 120.0}},
		{RuleGPUOverheat, map[string]any{"warning_celsius": 95.0}}, // above critical
		{RulePowerOnBattery, map[string]any{"battery_low_percent": -1.0}},
		{RulePowerOnBattery, map[string]any{"unknown": 1.0}},
	}
	for _, b := range bad {
		if _, err := h.m.PutRule(h.ctx, b.rule, RuleOverride{Params: b.params}); !core.IsCode(err, core.CodeInvalidArgument) {
			t.Errorf("%s %v: %v", b.rule, b.params, err)
		}
	}
	rules, problems := loadRules(h.home)
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	for _, x := range rules {
		if v, _ := paramFloat(x.Params, "warning_available_percent"); x.ID == RuleHostMemoryLow && v != 25 {
			t.Fatalf("reloaded %+v", x)
		}
	}
	// 20% available now alerts.
	fh.set(func(s *host.Snapshot) { s.Memory.AvailableBytes = 16 << 30 / 5 })
	h.resync()
	if n := len(activeOf(h, RuleHostMemoryLow)); n != 1 {
		t.Fatal("the new threshold applies")
	}
}
