package alert

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/probe"
	"github.com/Aimang2002/elysian/internal/registry"
)

// UnitSource is the part of the unit table the rules read.
type UnitSource interface {
	List() []registry.View
	Get(id core.UnitID) (registry.View, bool)
}

// ProviderStates reports providers that cannot be asked right now (kind
// -> reason); discovery supplies it.
type ProviderStates func() map[string]string

// DiskSource samples file systems (the stats sampler).
type DiskSource interface {
	Disk(paths []string) []core.DiskUsage
}

// Evaluator is a rule kind that can also evaluate the whole current state
// (after a manager restart, and periodically as a backup for dropped
// events). Resync returns a signal for every target whose condition holds
// and may omit the others: active alerts of the rule that Resync does not
// report are resolved.
type Evaluator interface {
	core.AlertEvaluator
	Resync(ctx context.Context, rule core.AlertRule) []core.AlertSignal
}

// unitEventTypes are the events unit rules look at.
var unitEventTypes = map[core.EventType]bool{
	core.EventUnitPhaseChanged: true, core.EventUnitHealthChanged: true, core.EventUnitSyncChanged: true,
	core.EventUnitSpecChanged: true, core.EventUnitStatusChanged: true,
}

func fingerprint(rule, target string) string { return rule + "|" + target }

// unitSeverity raises the rule's severity one level for protected and
// access path units (SPEC-0006 3.1).
func unitSeverity(rule core.AlertRule, v registry.View) core.Severity {
	if v.Unit.Spec.Protected || v.Unit.Spec.AccessPath {
		return rule.Severity.Raise()
	}
	return rule.Severity
}

// unitCond decides a unit rule for one unit.
type unitCond func(rule core.AlertRule, v registry.View) (active bool, summary, code string, params map[string]string)

// unitRule evaluates one condition per unit on unit events.
type unitRule struct {
	kind  string
	units UnitSource
	cond  unitCond
}

func (r *unitRule) Kind() string { return r.kind }

func (r *unitRule) signal(rule core.AlertRule, id core.UnitID) core.AlertSignal {
	sig := core.AlertSignal{Fingerprint: fingerprint(rule.ID, id.String()), RuleID: rule.ID, Unit: id, Target: id.String()}
	v, ok := r.units.Get(id)
	if !ok {
		return sig
	}
	sig.Active, sig.Summary, sig.ReasonCode, sig.ReasonParams = r.cond(rule, v)
	sig.Severity = unitSeverity(rule, v)
	return sig
}

func (r *unitRule) Evaluate(_ context.Context, rule core.AlertRule, ev core.Event) ([]core.AlertSignal, error) {
	if !unitEventTypes[ev.Type] || ev.Unit.IsZero() {
		return nil, nil
	}
	return []core.AlertSignal{r.signal(rule, ev.Unit)}, nil
}

func (r *unitRule) Resync(_ context.Context, rule core.AlertRule) []core.AlertSignal {
	var out []core.AlertSignal
	for _, v := range r.units.List() {
		if s := r.signal(rule, v.ID); s.Active {
			out = append(out, s)
		}
	}
	return out
}

func missing(s core.Status) bool {
	return s.ReasonCode == core.ReasonContainerMissing || s.ReasonCode == core.ReasonUnitNotFound
}

func stateText(s core.Status) string {
	t := string(s.Phase)
	if s.Exit != nil && s.Exit.Code != nil && s.Phase != core.PhaseRunning {
		t += fmt.Sprintf("，退出码 %d", *s.Exit.Code)
	}
	if s.Message != "" {
		t += "，" + s.Message
	}
	return t
}

func condUnitDown(_ core.AlertRule, v registry.View) (bool, string, string, map[string]string) {
	s := v.Status
	// Missing objects and unhealthy instances have their own rules.
	if s.Sync != core.SyncDrifted || s.Drift != core.DriftShouldRun || missing(s) ||
		(s.Phase == core.PhaseRunning && s.Health == core.HealthUnhealthy) {
		return false, "", "", nil
	}
	return true, "应该运行但没有运行（当前 " + stateText(s) + "）", "should_run", map[string]string{"phase": string(s.Phase)}
}

func condShouldStop(_ core.AlertRule, v registry.View) (bool, string, string, map[string]string) {
	if v.Status.Drift != core.DriftShouldStop {
		return false, "", "", nil
	}
	return true, "已暂停或停用，但仍在运行", "should_stop", nil
}

func condUnhealthy(_ core.AlertRule, v registry.View) (bool, string, string, map[string]string) {
	if v.Status.Health != core.HealthUnhealthy {
		return false, "", "", nil
	}
	msg := "健康检查失败"
	if v.Status.HealthMessage != "" {
		msg += "：" + v.Status.HealthMessage
	}
	return true, msg, "unhealthy", nil
}

func condFlapping(_ core.AlertRule, v registry.View) (bool, string, string, map[string]string) {
	s := v.Status
	if !s.Flapping {
		return false, "", "", nil
	}
	return true, fmt.Sprintf("%s内重启了 %d 次", humanDuration(time.Duration(s.RestartWindowSeconds)*time.Second), s.RecentRestarts), "flapping",
		map[string]string{"restarts": fmt.Sprint(s.RecentRestarts), "window_seconds": fmt.Sprint(s.RestartWindowSeconds)}
}

func condMissing(_ core.AlertRule, v registry.View) (bool, string, string, map[string]string) {
	s := v.Status
	if !missing(s) {
		return false, "", "", nil
	}
	if s.ReasonCode == core.ReasonContainerMissing {
		return true, "容器不存在", s.ReasonCode, s.ReasonParams
	}
	return true, "systemd 单元不存在", s.ReasonCode, s.ReasonParams
}

// --- access_path_degraded --------------------------------------------------

// AccessProbe runs one access_check (probe.CheckAccess in production).
type AccessProbe func(ctx context.Context, c core.AccessCheck, ignore []string) (probe.AccessResult, error)

// accessResult is the last probe of one unit.
type accessResult struct {
	down []string
	err  error
}

// accessRule: an access path unit with access_check is degraded while its
// probe reports proxies not running (ignoring ignore_proxies) or fails; one
// without access_check while it does not run.
type accessRule struct {
	units UnitSource
	mu    sync.Mutex
	last  map[core.UnitID]accessResult
}

func newAccessRule(units UnitSource) *accessRule {
	return &accessRule{units: units, last: map[core.UnitID]accessResult{}}
}

func (r *accessRule) Kind() string { return RuleAccessPathDegraded }

// record stores a probe result.
func (r *accessRule) record(id core.UnitID, res accessResult) {
	r.mu.Lock()
	r.last[id] = res
	r.mu.Unlock()
}

func (r *accessRule) signal(rule core.AlertRule, id core.UnitID) core.AlertSignal {
	sig := core.AlertSignal{Fingerprint: fingerprint(rule.ID, id.String()), RuleID: rule.ID, Unit: id, Target: id.String()}
	v, ok := r.units.Get(id)
	if !ok || !v.Unit.Spec.AccessPath {
		return sig
	}
	sig.Severity = unitSeverity(rule, v)
	if v.Unit.Spec.AccessCheck == nil {
		if v.Status.Phase != core.PhaseRunning {
			sig.Active, sig.Summary, sig.ReasonCode = true, "接入通道没有运行（当前 "+stateText(v.Status)+"）", "not_running"
		}
		return sig
	}
	r.mu.Lock()
	res, probed := r.last[id]
	r.mu.Unlock()
	switch {
	case !probed:
	case len(res.down) > 0:
		sig.Active, sig.ReasonCode = true, "proxies_down"
		sig.Summary = "以下代理不在运行：" + strings.Join(res.down, "、")
		sig.ReasonParams = map[string]string{"proxies": strings.Join(res.down, ",")}
	case res.err != nil:
		sig.Active, sig.ReasonCode = true, "probe_failed"
		sig.Summary = "接入通道探测失败：" + res.err.Error()
	}
	return sig
}

func (r *accessRule) Evaluate(_ context.Context, rule core.AlertRule, ev core.Event) ([]core.AlertSignal, error) {
	if !unitEventTypes[ev.Type] || ev.Unit.IsZero() {
		return nil, nil
	}
	return []core.AlertSignal{r.signal(rule, ev.Unit)}, nil
}

func (r *accessRule) Resync(_ context.Context, rule core.AlertRule) []core.AlertSignal {
	var out []core.AlertSignal
	for _, v := range r.units.List() {
		if s := r.signal(rule, v.ID); s.Active {
			out = append(out, s)
		}
	}
	return out
}

// --- provider_unavailable ---------------------------------------------------

type providerRule struct {
	units  UnitSource
	states ProviderStates
}

func (r *providerRule) Kind() string { return RuleProviderUnavailable }

// unavailable returns provider -> reason for providers that cannot be
// observed: any of their units reports so, or discovery cannot ask them.
func (r *providerRule) unavailable() map[string]string {
	out := map[string]string{}
	if r.states != nil {
		for k, why := range r.states() {
			out[k] = why
		}
	}
	for _, v := range r.units.List() {
		if v.Status.ProviderUnavailable {
			if _, ok := out[v.ID.Provider]; !ok {
				why := v.Status.Message
				if why == "" {
					why = v.Status.ReasonCode
				}
				out[v.ID.Provider] = why
			}
		}
	}
	return out
}

func (r *providerRule) all(rule core.AlertRule) []core.AlertSignal {
	un := r.unavailable()
	kinds := make([]string, 0, len(un))
	for k := range un {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	out := make([]core.AlertSignal, 0, len(kinds))
	for _, k := range kinds {
		summary := "来源 " + k + " 不可用"
		if un[k] != "" {
			summary += "：" + un[k]
		}
		out = append(out, core.AlertSignal{Fingerprint: fingerprint(rule.ID, k), RuleID: rule.ID, Target: k, Active: true,
			Summary: summary, ReasonCode: "provider_unavailable", ReasonParams: map[string]string{"provider": k},
			Labels: map[string]string{"provider": k}})
	}
	return out
}

func (r *providerRule) Evaluate(_ context.Context, rule core.AlertRule, ev core.Event) ([]core.AlertSignal, error) {
	if ev.Type != core.EventDiscoveredChanged && !unitEventTypes[ev.Type] {
		return nil, nil
	}
	// Signals for every provider: active ones from the state, inactive
	// ones for providers that were reported unavailable before are
	// derived by the manager (resyncLike).
	return r.all(rule), nil
}

func (r *providerRule) Resync(_ context.Context, rule core.AlertRule) []core.AlertSignal {
	return r.all(rule)
}

// resyncLike marks evaluators whose Evaluate returns the complete set of
// active targets: the manager resolves the rule's other alerts after each
// evaluation.
type resyncLike interface{ completeOnEvaluate() }

func (r *providerRule) completeOnEvaluate() {}

// --- disk_usage ------------------------------------------------------------------

type diskRule struct {
	disk DiskSource
}

func (r *diskRule) Kind() string { return RuleDiskUsage }

func (r *diskRule) Evaluate(context.Context, core.AlertRule, core.Event) ([]core.AlertSignal, error) {
	return nil, nil
}

func (r *diskRule) Resync(_ context.Context, rule core.AlertRule) []core.AlertSignal {
	if r.disk == nil {
		return nil
	}
	mounts, _ := paramStrings(rule.Params, "mounts")
	warn, _ := paramFloat(rule.Params, "warning_percent")
	crit, _ := paramFloat(rule.Params, "critical_percent")
	var out []core.AlertSignal
	for _, d := range r.disk.Disk(mounts) {
		if warn <= 0 || d.Percent < warn {
			continue
		}
		sev, limit := core.SeverityWarning, warn
		if crit > 0 && d.Percent >= crit {
			sev, limit = core.SeverityCritical, crit
		}
		out = append(out, core.AlertSignal{Fingerprint: fingerprint(rule.ID, d.Path), RuleID: rule.ID, Target: d.Path, Active: true,
			Severity: sev, ReasonCode: "disk_usage",
			Summary:      fmt.Sprintf("%s 所在分区已用 %.1f%%（阈值 %.0f%%），剩余 %s", d.Path, d.Percent, limit, humanBytes(d.TotalBytes-d.UsedBytes)),
			ReasonParams: map[string]string{"path": d.Path, "percent": fmt.Sprintf("%.1f", d.Percent)}})
	}
	return out
}

func humanBytes(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}

// --- data_disk_low ------------------------------------------------------------------

// storageRule is active while the panel's own disk guard is below its low
// mark (SPEC-0013 A5): the panel has stopped writing data it can lose.
type storageRule struct {
	guard core.StorageGuard
}

func (r *storageRule) Kind() string { return RuleDataDiskLow }

func (r *storageRule) Evaluate(context.Context, core.AlertRule, core.Event) ([]core.AlertSignal, error) {
	return nil, nil
}

func (r *storageRule) Resync(_ context.Context, rule core.AlertRule) []core.AlertSignal {
	if r.guard == nil {
		return nil
	}
	st := r.guard.StorageStatus()
	if !st.Known || st.Level < core.StorageLow {
		return []core.AlertSignal{}
	}
	pct := 0.0
	if st.TotalBytes > 0 {
		pct = float64(st.AvailableBytes) * 100 / float64(st.TotalBytes)
	}
	what := "面板已停止写入资源历史"
	if st.Level >= core.StorageCritical {
		what = "面板已停止写入资源历史，审计只记拒绝和失败"
	}
	return []core.AlertSignal{{Fingerprint: fingerprint(rule.ID, st.Path), RuleID: rule.ID, Target: st.Path, Active: true,
		ReasonCode: "data_disk_" + st.Level.String(),
		Summary:    fmt.Sprintf("数据目录 %s 所在磁盘只剩 %s（%.1f%%），%s", st.Path, humanBytes(st.AvailableBytes), pct, what),
		ReasonParams: map[string]string{"path": st.Path, "available_bytes": fmt.Sprint(st.AvailableBytes),
			"level": st.Level.String()}}}
}

// --- boot_not_ready ----------------------------------------------------------------

// bootRule is active while the latest settled boot session left units
// not ready and at least one of them is still not up.
type bootRule struct {
	units UnitSource
	boots core.BootStore
	// report renders a settled session (the manager's boot report).
	report func(b core.BootSession) string
}

func (r *bootRule) Kind() string { return RuleBootNotReady }

func (r *bootRule) Evaluate(ctx context.Context, rule core.AlertRule, ev core.Event) ([]core.AlertSignal, error) {
	if ev.Type != core.EventBootSettled && ev.Type != core.EventBootStarted && !unitEventTypes[ev.Type] {
		return nil, nil
	}
	return r.Resync(ctx, rule), nil
}

func (r *bootRule) completeOnEvaluate() {}

func unitUp(v registry.View) bool {
	s := v.Status
	return s.Sync == core.SyncOK || s.Sync == core.SyncHeld
}

func (r *bootRule) Resync(ctx context.Context, rule core.AlertRule) []core.AlertSignal {
	if r.boots == nil {
		return nil
	}
	b, err := r.boots.LatestBoot(ctx)
	if err != nil || b == nil || b.SettledAt.IsZero() || b.Summary == nil || b.Summary.NotReady == 0 {
		return nil
	}
	var still []string
	for _, u := range b.Units {
		if u.Outcome == "ready" {
			continue
		}
		if v, ok := r.units.Get(u.Unit); ok && unitUp(v) {
			continue
		}
		still = append(still, u.Unit.String())
	}
	if len(still) == 0 {
		return nil
	}
	summary := fmt.Sprintf("开机后 %d 个服务没有就绪", b.Summary.NotReady)
	if r.report != nil {
		summary = r.report(*b)
	}
	labels := map[string]string{"boot_id": b.ID}
	if b.Simulated {
		labels["simulated"] = "true"
	}
	return []core.AlertSignal{{Fingerprint: fingerprint(rule.ID, b.ID), RuleID: rule.ID, Target: b.ID, Active: true,
		Summary: summary, ReasonCode: "boot_not_ready", Labels: labels,
		ReasonParams: map[string]string{"not_ready": fmt.Sprint(b.Summary.NotReady), "units": strings.Join(still, ",")}}}
}

// --- manager_restarted ----------------------------------------------------------

// managerRule has no condition of its own: the manager raises its signal
// at start-up when the previous run did not exit cleanly. The alert is
// one-shot: acknowledging it resolves it.
type managerRule struct{}

func (managerRule) Kind() string { return RuleManagerRestarted }

func (managerRule) Evaluate(context.Context, core.AlertRule, core.Event) ([]core.AlertSignal, error) {
	return nil, nil
}

// oneShot rules have no condition that can disappear: acknowledging their
// alert resolves it, without a recovery notification.
func oneShot(rule string) bool { return rule == RuleManagerRestarted }

// unitRuleKinds are the rules held back during a boot (grace period) and
// subject to dependency suppression.
func unitRuleKind(rule string) bool { return strings.HasPrefix(rule, "unit_") }
