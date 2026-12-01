package alert

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// RuleApproval is the route category of approval reminders (SPEC-0007
// 3.2): routes match it by rule name; without such a route the reminder
// goes to the channel named qq, the default.
const RuleApproval = "approval"

// DefaultApprovalChannel receives approval reminders when no route names
// the approval rule.
const DefaultApprovalChannel = "qq"

const (
	metaHeldApprovals  = "held_approvals"
	metaApprovalDigest = "approval_digest_last_end"
)

// actionTitles name job actions in reminders.
var actionTitles = map[core.Action]string{
	core.ActionStart: "启动", core.ActionStop: "停止", core.ActionRestart: "重启", core.ActionApply: "保存服务定义",
	core.ActionDelete: "删除", core.ActionEnable: "开启开机自启", core.ActionDisable: "关闭开机自启",
	core.ActionBootPush: "同步开机设置到来源", core.ActionBootPull: "从来源读取开机设置", core.ActionBootStart: "开机启动",
	core.ActionAdopt: "纳管", core.ActionIgnore: "忽略", core.ActionUnignore: "取消忽略",
}

// QuietUntil reports whether t is inside the notification quiet hours and
// when they end. It is safe to call from any goroutine (the job engine
// uses it to give night tickets a longer expiry).
func (m *Manager) QuietUntil(t time.Time) (time.Time, bool) {
	m.mu.Lock()
	q := m.snapCfg.QuietHours
	m.mu.Unlock()
	_, to, in, ok := quietWindow(q, t.In(m.opts.Location))
	return to, ok && in
}

// approvalChannels are the available channels of the routes naming the
// approval rule, or the default channel when no route names it.
func (m *Manager) approvalChannels() []string {
	want := map[string]bool{}
	named := false
	for _, r := range m.cfg.Routes {
		if slices.Contains(r.Match.Rules, RuleApproval) {
			named = true
			for _, c := range r.Channels {
				want[c] = true
			}
		}
	}
	if !named {
		want[DefaultApprovalChannel] = true
	}
	var out []string
	for _, name := range slices.Sorted(maps.Keys(want)) {
		cfg, ok := m.channel(name)
		if !ok {
			continue
		}
		if ok, _ := m.available(cfg); ok {
			out = append(out, name)
		}
	}
	return out
}

func approvalTitle(a core.Approval) string {
	what := actionTitles[a.Action]
	if what == "" {
		what = string(a.Action)
	}
	var names []string
	for _, t := range a.Targets {
		names = append(names, t.Name)
	}
	for _, o := range a.Objects {
		if a.Action != core.ActionAdopt {
			names = append(names, o.Name)
		}
	}
	if len(names) > 3 {
		names = append(names[:3], fmt.Sprintf("等 %d 个", len(names)))
	}
	return what + " " + strings.Join(names, "、")
}

func requester(a core.Approval) string {
	if a.Principal.Name != "" {
		return fmt.Sprintf("%s（%s）", a.Principal.Name, a.Principal.String())
	}
	return a.Principal.String()
}

func (m *Manager) approvalLink(id string) []core.Link {
	if m.cfg.PublicURL == "" {
		return nil
	}
	return []core.Link{{Title: "去审批", URL: strings.TrimRight(m.cfg.PublicURL, "/") + "/approvals/" + id}}
}

// approvalMessage is the reminder of one ticket: action, targets,
// requester, reason, expiry and the link to the approval page.
func (m *Manager) approvalMessage(a core.Approval, now time.Time) core.Message {
	loc := m.opts.Location
	lines := []string{"发起：" + requester(a)}
	if a.Reason != "" {
		lines = append(lines, "理由："+a.Reason)
	}
	lines = append(lines, "风险："+a.Risk.String(), "过期："+a.ExpiresAt.In(loc).Format("01-02 15:04"))
	return core.Message{Title: "🛂 待审批 · " + approvalTitle(a), Body: strings.Join(lines, "\n"), Severity: core.SeverityWarning,
		Time: now, Labels: map[string]string{"rule": RuleApproval, "approval_id": a.ID}, Links: m.approvalLink(a.ID)}
}

// onApprovalCreated sends the reminder of a new ticket, or holds it for
// the morning summary during the quiet hours.
func (m *Manager) onApprovalCreated(ctx context.Context, ev core.Event, now time.Time) {
	id, _ := ev.Data["id"].(string)
	if id == "" || m.opts.Approvals == nil {
		return
	}
	a, err := m.opts.Approvals.GetApproval(ctx, id)
	if err != nil {
		m.log.Warn("approval reminder: load ticket", "approval", id, "err", err)
		return
	}
	if m.quiet(now) {
		var held []string
		if v, ok, _ := m.opts.Store.GetAlertMeta(ctx, metaHeldApprovals); ok && v != "" {
			_ = json.Unmarshal([]byte(v), &held)
		}
		held = append(held, id)
		b, _ := json.Marshal(held)
		if err := m.opts.Store.SetAlertMeta(ctx, metaHeldApprovals, string(b)); err != nil {
			m.log.Error("hold approval reminder", "err", err)
		}
		return
	}
	chans := m.approvalChannels()
	if len(chans) == 0 {
		m.log.Warn("approval reminder: no available channel", "approval", id)
		return
	}
	msg := m.approvalMessage(*a, now)
	for _, ch := range chans {
		m.enqueue(ch, queued{msg: msg, refs: map[string]notifyKind{}}, now)
	}
}

// approvalDigest sends, once a quiet window has ended, one summary of the
// tickets created during it that are still waiting (SPEC-0007 open
// question 1: the morning summary, 08:00 by default).
func (m *Manager) approvalDigest(ctx context.Context, now time.Time) {
	if m.opts.Approvals == nil {
		return
	}
	_, to, in, ok := quietWindow(m.cfg.QuietHours, now.In(m.opts.Location))
	if !ok || in {
		return
	}
	v, found, err := m.opts.Store.GetAlertMeta(ctx, metaApprovalDigest)
	if err != nil {
		return
	}
	if found {
		if last, perr := time.Parse(time.RFC3339, v); perr == nil && !last.Before(to) {
			return
		}
	}
	if err := m.opts.Store.SetAlertMeta(ctx, metaApprovalDigest, to.UTC().Format(time.RFC3339)); err != nil {
		return
	}
	held, ok2, _ := m.opts.Store.GetAlertMeta(ctx, metaHeldApprovals)
	if !ok2 || held == "" {
		return
	}
	_ = m.opts.Store.SetAlertMeta(ctx, metaHeldApprovals, "")
	var ids []string
	_ = json.Unmarshal([]byte(held), &ids)
	var lines []string
	loc := m.opts.Location
	for _, id := range ids {
		a, err := m.opts.Approvals.GetApproval(ctx, id)
		if err != nil || a.State != core.ApprovalPending {
			continue
		}
		line := fmt.Sprintf("· %s — %s，%s 过期", approvalTitle(*a), requester(*a), a.ExpiresAt.In(loc).Format("15:04"))
		if a.Reason != "" {
			line += "；理由：" + a.Reason
		}
		if l := m.approvalLink(a.ID); len(l) > 0 {
			line += "\n  " + l[0].URL
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return
	}
	msg := core.Message{Title: fmt.Sprintf("🛂 夜间待审批汇总 · %d 张", len(lines)), Body: strings.Join(lines, "\n"),
		Severity: core.SeverityWarning, Time: now, Labels: map[string]string{"rule": RuleApproval}}
	if m.cfg.PublicURL != "" {
		msg.Links = []core.Link{{Title: "待审批", URL: strings.TrimRight(m.cfg.PublicURL, "/") + "/approvals"}}
	}
	for _, ch := range m.approvalChannels() {
		m.enqueue(ch, queued{msg: msg, refs: map[string]notifyKind{}}, now)
	}
}
