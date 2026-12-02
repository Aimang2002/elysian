package alert

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/host"
)

// Host rules (SPEC-0008 3.4).
const (
	RuleHostMemoryLow    = "host_memory_low"
	RuleHostCPUSaturated = "host_cpu_saturated"
	RuleGPUOverheat      = "gpu_overheat"
	RulePowerOnBattery   = "power_on_battery"
)

// Reasons a host rule does not apply (AlertRule.NotApplicable).
const (
	NotApplicableNoGPU        = "no_gpu"
	NotApplicableNoGPUMetrics = "no_gpu_metrics"
	NotApplicableNoBattery    = "no_battery"
	NotApplicableUnsupported  = "unsupported_platform"
)

// cpuWindow is the window host_cpu_saturated averages over, so that one
// quiet sample does not restart its 10 minutes.
const cpuWindow = time.Minute

// HostSource is the host sampler as the host rules and their messages
// see it (host.Service).
type HostSource interface {
	Snapshot() host.Snapshot
	CPUMean(window time.Duration) (float64, bool)
	TopUsage(by host.TopBy, limit int) host.Top
}

// hostRule evaluates one host condition on every host.sample (and on
// resync); each evaluation is complete.
type hostRule struct {
	kind string
	src  HostSource
	cond func(rule core.AlertRule, snap host.Snapshot, src HostSource) []core.AlertSignal
	// applies returns a NotApplicable code ("" when it applies).
	applies func(snap host.Snapshot) string
}

func (r *hostRule) Kind() string { return r.kind }

func (r *hostRule) completeOnEvaluate() {}

func (r *hostRule) signals(rule core.AlertRule) []core.AlertSignal {
	if r.src == nil {
		return nil
	}
	snap := r.src.Snapshot()
	if !snap.Supported || snap.Time.IsZero() {
		return nil // no sample yet: nothing is decided
	}
	if r.applies(snap) != "" {
		return []core.AlertSignal{}
	}
	out := r.cond(rule, snap, r.src)
	if out == nil {
		out = []core.AlertSignal{}
	}
	return out
}

func (r *hostRule) Evaluate(_ context.Context, rule core.AlertRule, ev core.Event) ([]core.AlertSignal, error) {
	if ev.Type != core.EventHostSample {
		return nil, nil
	}
	return r.signals(rule), nil
}

func (r *hostRule) Resync(_ context.Context, rule core.AlertRule) []core.AlertSignal {
	return r.signals(rule)
}

// notApplicable reports why the rule does not apply right now.
func (r *hostRule) notApplicable() string {
	if r.src == nil {
		return ""
	}
	snap := r.src.Snapshot()
	if !snap.Supported {
		return NotApplicableUnsupported
	}
	if snap.Time.IsZero() {
		return "" // not known before the first sample
	}
	return r.applies(snap)
}

func appliesAlways(host.Snapshot) string { return "" }

func appliesGPU(s host.Snapshot) string {
	if !s.GPUDetected || len(s.GPUs) == 0 {
		return NotApplicableNoGPU
	}
	for _, g := range s.GPUs {
		if g.State != host.GPUNoMetrics {
			return ""
		}
	}
	return NotApplicableNoGPUMetrics
}

func appliesBattery(s host.Snapshot) string {
	if len(s.Power.Batteries) == 0 {
		return NotApplicableNoBattery
	}
	return ""
}

func newHostRules(src HostSource) []*hostRule {
	return []*hostRule{
		{kind: RuleHostMemoryLow, src: src, cond: condMemoryLow, applies: appliesAlways},
		{kind: RuleHostCPUSaturated, src: src, cond: condCPUSaturated, applies: appliesAlways},
		{kind: RuleGPUOverheat, src: src, cond: condGPUOverheat, applies: appliesGPU},
		{kind: RulePowerOnBattery, src: src, cond: condOnBattery, applies: appliesBattery},
	}
}

func hostSignal(rule core.AlertRule, target string) core.AlertSignal {
	return core.AlertSignal{Fingerprint: fingerprint(rule.ID, target), RuleID: rule.ID, Target: target, Active: true}
}

func condMemoryLow(rule core.AlertRule, s host.Snapshot, _ HostSource) []core.AlertSignal {
	m := s.Memory
	if m == nil || m.TotalBytes == 0 {
		return nil
	}
	warn, _ := paramFloat(rule.Params, "warning_available_percent")
	crit, _ := paramFloat(rule.Params, "critical_available_percent")
	avail := float64(m.AvailableBytes) * 100 / float64(m.TotalBytes)
	if avail >= warn {
		return nil
	}
	sig := hostSignal(rule, "memory")
	sig.Severity, sig.ReasonCode = core.SeverityWarning, "memory_low"
	limit := warn
	if avail < crit {
		sig.Severity, limit = core.SeverityCritical, crit
	}
	sig.Summary = fmt.Sprintf("可用内存只剩 %.0f%%（阈值 %.0f%%）", avail, limit)
	sig.ReasonParams = map[string]string{"available_percent": fmt.Sprintf("%.0f", avail), "threshold_percent": fmt.Sprintf("%.0f", limit)}
	return []core.AlertSignal{sig}
}

func condCPUSaturated(rule core.AlertRule, _ host.Snapshot, src HostSource) []core.AlertSignal {
	limit, _ := paramFloat(rule.Params, "percent")
	mean, ok := src.CPUMean(cpuWindow)
	if !ok || mean <= limit {
		return nil
	}
	sig := hostSignal(rule, "cpu")
	sig.ReasonCode = "cpu_saturated"
	sig.Summary = fmt.Sprintf("CPU 使用率 %.0f%%（最近 1 分钟平均，阈值 %.0f%%）", mean, limit)
	sig.ReasonParams = map[string]string{"percent": fmt.Sprintf("%.0f", mean), "threshold_percent": fmt.Sprintf("%.0f", limit)}
	return []core.AlertSignal{sig}
}

func condGPUOverheat(rule core.AlertRule, s host.Snapshot, _ HostSource) []core.AlertSignal {
	warn, _ := paramFloat(rule.Params, "warning_celsius")
	crit, _ := paramFloat(rule.Params, "critical_celsius")
	var out []core.AlertSignal
	for _, g := range s.GPUs {
		if g.State != host.GPUOK || g.TemperatureCelsius == nil || *g.TemperatureCelsius <= warn {
			continue
		}
		t := *g.TemperatureCelsius
		sig := hostSignal(rule, g.ID)
		sig.Severity, sig.ReasonCode = core.SeverityWarning, "gpu_overheat"
		limit := warn
		if t > crit {
			sig.Severity, limit = core.SeverityCritical, crit
		}
		sig.Summary = fmt.Sprintf("%s 温度 %.0f °C（阈值 %.0f °C）", g.Name, t, limit)
		sig.ReasonParams = map[string]string{"gpu": g.ID, "celsius": fmt.Sprintf("%.0f", t), "threshold_celsius": fmt.Sprintf("%.0f", limit)}
		sig.Labels = map[string]string{"gpu": g.ID}
		out = append(out, sig)
	}
	return out
}

func condOnBattery(rule core.AlertRule, s host.Snapshot, _ HostSource) []core.AlertSignal {
	if !s.Power.OnBattery() {
		return nil
	}
	low, _ := paramFloat(rule.Params, "battery_low_percent")
	level := -1
	for _, b := range s.Power.Batteries {
		if b.CapacityPercent != nil && (level < 0 || *b.CapacityPercent < level) {
			level = *b.CapacityPercent
		}
	}
	sig := hostSignal(rule, "power")
	sig.ReasonCode = "on_battery"
	sig.Summary = "交流电已断开，正在用电池供电"
	sig.ReasonParams = map[string]string{}
	if level >= 0 {
		sig.Summary += fmt.Sprintf("（电量 %d%%）", level)
		sig.ReasonParams["battery_percent"] = fmt.Sprint(level)
		if float64(level) < low {
			sig.ReasonCode, sig.Renotify = "battery_low", true
			sig.Summary = fmt.Sprintf("交流电已断开，正在用电池供电；电量低：剩余 %d%%", level)
		}
	}
	return []core.AlertSignal{sig}
}

// validateHostParams checks the thresholds of the host rules.
func validateHostParams(rule string, p map[string]any) error {
	switch rule {
	case RuleHostMemoryLow:
		w, ok1 := paramFloat(p, "warning_available_percent")
		c, ok2 := paramFloat(p, "critical_available_percent")
		if !ok1 || !ok2 || c <= 0 || w > 100 || c > w {
			return core.NewError(core.CodeInvalidArgument, "warning_available_percent and critical_available_percent must be between 0 and 100, critical not above warning")
		}
	case RuleHostCPUSaturated:
		if v, ok := paramFloat(p, "percent"); !ok || v <= 0 || v > 100 {
			return core.NewError(core.CodeInvalidArgument, "percent must be between 0 and 100")
		}
	case RuleGPUOverheat:
		w, ok1 := paramFloat(p, "warning_celsius")
		c, ok2 := paramFloat(p, "critical_celsius")
		if !ok1 || !ok2 || w <= 0 || c > 150 || w > c {
			return core.NewError(core.CodeInvalidArgument, "warning_celsius and critical_celsius must be between 0 and 150, warning not above critical")
		}
	case RulePowerOnBattery:
		if v, ok := paramFloat(p, "battery_low_percent"); !ok || v < 0 || v > 100 {
			return core.NewError(core.CodeInvalidArgument, "battery_low_percent must be between 0 and 100")
		}
	}
	return nil
}

// hostRule reports whether rule is one of the host rules.
func isHostRule(rule string) bool {
	switch rule {
	case RuleHostMemoryLow, RuleHostCPUSaturated, RuleGPUOverheat, RulePowerOnBattery:
		return true
	}
	return false
}

// hostTargetTitle names a host alert's target in notifications.
func (m *Manager) hostTargetTitle(a core.Alert) string {
	switch a.RuleID {
	case RuleHostMemoryLow:
		return "内存"
	case RuleHostCPUSaturated:
		return "CPU"
	case RulePowerOnBattery:
		return "电源"
	case RuleGPUOverheat:
		if m.opts.Host != nil {
			for _, g := range m.opts.Host.Snapshot().GPUs {
				if g.ID == a.Target {
					return g.Name
				}
			}
		}
		return "GPU " + a.Target
	}
	return a.Target
}

// hostTopLines lists the three managed units using most of what the alert
// is about, and "other" (SPEC-0008 3.4).
func (m *Manager) hostTopLines(a core.Alert) string {
	if m.opts.Host == nil {
		return ""
	}
	by := host.TopCPU
	switch a.RuleID {
	case RuleHostMemoryLow:
		by = host.TopMem
	case RuleGPUOverheat:
		by = host.TopGPUMem
	}
	top := m.opts.Host.TopUsage(by, 3)
	if len(top.Items) == 0 && top.Total == nil {
		return ""
	}
	format := func(v float64) string {
		if top.Unit == host.UnitPercent {
			return fmt.Sprintf("%.1f 核", v/100)
		}
		return humanBytes(uint64(max(v, 0)))
	}
	label := map[host.TopBy]string{host.TopCPU: "CPU", host.TopMem: "内存", host.TopGPUMem: "显存"}[by]
	lines := []string{"占用" + label + "最多："}
	for _, it := range top.Items {
		name := it.Unit
		if id, err := core.ParseUnitID(it.Unit); err == nil {
			name = id.Name
			if v, ok := m.opts.Units.Get(id); ok && v.Unit.Metadata.Title != "" {
				name = v.Unit.Metadata.Title
			}
		}
		lines = append(lines, "· "+name+" "+format(it.Value))
	}
	if top.Total != nil {
		lines = append(lines, "· 其它（未托管）"+format(top.Other))
	}
	return strings.Join(lines, "\n")
}

// hostDetails is what a host alert's notification adds to the summary:
// the battery's remaining time (power_on_battery) and the top users.
func (m *Manager) hostDetails(a core.Alert) string {
	var parts []string
	if a.RuleID == RulePowerOnBattery && m.opts.Host != nil {
		for _, b := range m.opts.Host.Snapshot().Power.Batteries {
			if b.SecondsRemaining != nil && b.Status == "discharging" {
				parts = append(parts, fmt.Sprintf("%s 预计还能用 %s", b.Name, humanDuration(time.Duration(*b.SecondsRemaining)*time.Second)))
			}
		}
	}
	if top := m.hostTopLines(a); top != "" {
		parts = append(parts, top)
	}
	return strings.Join(parts, "\n")
}
