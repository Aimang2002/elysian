package alert

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// RuleTitles are the rules' display names in notifications (the web UI
// has its own translations).
var RuleTitles = map[string]string{
	RuleUnitDown:            "应开未开",
	RuleUnitShouldStop:      "不该运行却在运行",
	RuleUnitUnhealthy:       "不健康",
	RuleUnitFlapping:        "反复重启",
	RuleUnitMissing:         "对象不存在",
	RuleProviderUnavailable: "来源不可用",
	RuleBootNotReady:        "开机未就绪",
	RuleManagerRestarted:    "管理器异常重启",
	RuleDiskUsage:           "磁盘使用率",
	RuleAccessPathDegraded:  "接入通道断开",
	RuleDataDiskLow:         "数据盘空间不足",
	RuleBootReport:          "开机报告",
	RuleHostMemoryLow:       "内存不足",
	RuleHostCPUSaturated:    "CPU 持续满载",
	RuleGPUOverheat:         "GPU 过热",
	RulePowerOnBattery:      "断电（电池供电）",
}

func ruleTitle(rule string) string {
	if t, ok := RuleTitles[rule]; ok {
		return t
	}
	return rule
}

func severityIcon(s core.Severity) string {
	switch s {
	case core.SeverityCritical:
		return "🔴"
	case core.SeverityWarning:
		return "🟠"
	}
	return "🔵"
}

// notifyKind is why a notification about an alert is sent.
type notifyKind int

const (
	notifyFired notifyKind = iota
	notifyReminder
	notifyEscalated
	notifyRecovery
	// notifyWorsened: the condition got worse without a severity change.
	notifyWorsened
)

const timeLayout = "2006-01-02 15:04:05"

// humanDuration renders a duration in Chinese ("2 小时 5 分钟").
func humanDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	}
	d = d.Round(time.Minute)
	days, h, m := int(d.Hours())/24, int(d.Hours())%24, int(d.Minutes())%60
	var parts []string
	if days > 0 {
		parts = append(parts, fmt.Sprintf("%d 天", days))
	}
	if h > 0 {
		parts = append(parts, fmt.Sprintf("%d 小时", h))
	}
	if m > 0 {
		parts = append(parts, fmt.Sprintf("%d 分钟", m))
	}
	return strings.Join(parts, " ")
}

// targetTitle is what a notification calls the alert's target: the unit's
// title (or name), "来源 docker", the path, the boot or the manager.
func (m *Manager) targetTitle(a core.Alert) string {
	if !a.Unit.IsZero() {
		if v, ok := m.opts.Units.Get(a.Unit); ok && v.Unit.Metadata.Title != "" {
			return v.Unit.Metadata.Title
		}
		return a.Unit.Name
	}
	if isHostRule(a.RuleID) {
		return m.hostTargetTitle(a)
	}
	switch a.RuleID {
	case RuleProviderUnavailable:
		return "来源 " + a.Target
	case RuleBootNotReady:
		if a.Labels["simulated"] == "true" {
			return "开机（模拟）"
		}
		return "开机"
	case RuleManagerRestarted:
		return "Elysian 管理器"
	}
	return a.Target
}

// ResourcesPath is the web path of the resources page, linked from the
// host rules' notifications.
const ResourcesPath = "/resources"

// link is the panel link of an alert (empty without public_url).
func link(publicURL string, a core.Alert) string {
	if publicURL == "" {
		return ""
	}
	base := strings.TrimRight(publicURL, "/")
	if !a.Unit.IsZero() {
		return base + "/units/" + a.Unit.String()
	}
	if isHostRule(a.RuleID) {
		return base + ResourcesPath // the resources page (SPEC-0008 3.4)
	}
	return base + "/alerts/" + a.ID
}

// alertMessage renders the notification of SPEC-0006 3.4: the first line
// "🔴 critical · 迅雷 · 反复重启", then the reason, the time and the link.
func (m *Manager) alertMessage(a core.Alert, kind notifyKind, now time.Time, publicURL string) core.Message {
	loc := m.opts.Location
	title := fmt.Sprintf("%s %s · %s · %s", severityIcon(a.Severity), a.Severity, m.targetTitle(a), ruleTitle(a.RuleID))
	reason := a.Summary
	when := a.FiredAt
	if when.IsZero() {
		when = now
	}
	switch kind {
	case notifyReminder:
		title += "（仍未恢复）"
		reason += fmt.Sprintf("\n已持续 %s", humanDuration(now.Sub(a.StartsAt)))
	case notifyEscalated:
		title += "（升级）"
	case notifyWorsened:
		title += "（加重）"
	case notifyRecovery:
		title = fmt.Sprintf("✅ 已恢复 · %s · %s", m.targetTitle(a), ruleTitle(a.RuleID))
		reason = fmt.Sprintf("持续 %s；原因：%s", humanDuration(a.ResolvedAt.Sub(a.StartsAt)), a.Summary)
		when = a.ResolvedAt
	}
	if kind != notifyRecovery && isHostRule(a.RuleID) {
		if extra := m.hostDetails(a); extra != "" {
			reason += "\n" + extra
		}
	}
	msg := core.Message{Title: title, Body: reason + "\n" + when.In(loc).Format(timeLayout), Severity: a.Severity, Time: now,
		Labels: map[string]string{"alert_id": a.ID, "rule": a.RuleID, "target": a.Target, "state": string(a.State)}}
	if l := link(publicURL, a); l != "" {
		msg.Links = []core.Link{{Title: "面板", URL: l}}
	}
	return msg
}

// bootReport renders a settled boot session (SPEC-0006 3.5): when, how
// long, how many units became ready, which did not and why, and whether
// the previous shutdown was unclean (only when it is known).
func (m *Manager) bootReport(b core.BootSession) string {
	loc := m.opts.Location
	var sb strings.Builder
	if b.Simulated {
		sb.WriteString("【模拟】")
	}
	fmt.Fprintf(&sb, "开机时间 %s", b.StartedAt.In(loc).Format(timeLayout))
	if b.Summary != nil {
		fmt.Fprintf(&sb, "，耗时 %s，就绪 %d/%d", humanDuration(time.Duration(b.Summary.DurationSeconds*float64(time.Second))),
			b.Summary.Ready, b.Summary.Total)
	}
	var bad []string
	for _, u := range b.Units {
		if u.Outcome == "ready" {
			continue
		}
		name := u.Unit.Name
		if v, ok := m.opts.Units.Get(u.Unit); ok && v.Unit.Metadata.Title != "" {
			name = v.Unit.Metadata.Title
		}
		bad = append(bad, fmt.Sprintf("· %s：%s", name, bootReason(u)))
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		sb.WriteString("\n没有就绪：\n" + strings.Join(bad, "\n"))
	}
	if !b.Simulated && b.ID == m.opts.BootID && m.opts.NewBoot && m.opts.UncleanShutdown {
		sb.WriteString("\n上次关机前管理器没有正常退出，可能是断电或强制关机")
	}
	return sb.String()
}

// bootReason explains a boot unit that is not ready.
func bootReason(u core.BootUnit) string {
	p := u.ReasonParams
	switch u.ReasonCode {
	case core.BootStartFailed:
		if p["detail"] != "" {
			return "启动失败（" + p["detail"] + "）"
		}
		return "启动失败"
	case core.BootDependencyFailed:
		return "依赖 " + p["unit"] + " 没有就绪"
	case core.BootStillStarting:
		return "仍在启动"
	case core.BootUnstable:
		return "运行不稳定，反复重启"
	case core.BootProviderUnavailable:
		return "来源不可用"
	case core.BootNotReady:
		if p["health"] == string(core.HealthUnhealthy) {
			return "不健康"
		}
		if p["phase"] != "" {
			return "没有运行（" + p["phase"] + "）"
		}
		return "没有就绪"
	}
	if u.ReasonCode != "" {
		return u.ReasonCode
	}
	return "没有就绪"
}

// merge combines queued messages into one (10-second coalescing).
func merge(msgs []core.Message, loc *time.Location) core.Message {
	if len(msgs) == 1 {
		return msgs[0]
	}
	sev := core.SeverityInfo
	var lines []string
	var links []core.Link
	for _, m := range msgs {
		if m.Severity.Rank() > sev.Rank() {
			sev = m.Severity
		}
		first, _, _ := strings.Cut(m.Body, "\n")
		lines = append(lines, m.Title+"\n  "+first)
		if len(links) == 0 && len(m.Links) > 0 {
			links = m.Links
		}
	}
	last := msgs[len(msgs)-1].Time
	return core.Message{Title: fmt.Sprintf("%s %d 条通知", severityIcon(sev), len(msgs)), Severity: sev, Time: last,
		Body: strings.Join(lines, "\n") + "\n" + last.In(loc).Format(timeLayout), Links: links}
}
