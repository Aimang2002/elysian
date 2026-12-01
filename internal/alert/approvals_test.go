package alert

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

func withApprovals(o *Options) { o.Approvals = o.Store.(core.ApprovalStore) }

func (h *harness) ticket(id string, state core.ApprovalState) core.Approval {
	h.t.Helper()
	now := h.clock.Now()
	a := core.Approval{ID: id, JobID: "j_" + id, State: state, Principal: core.Principal{Kind: core.PrincipalAgent, ID: "t_ai", Name: "claude-local"},
		Chain: []string{"agent:t_ai"}, Reason: "web keeps failing", Action: core.ActionStop, Targets: []core.UnitID{uid("web")},
		PlanHash: "h", Risk: core.RiskR2, CreatedAt: now, ExpiresAt: now.Add(30 * time.Minute)}
	if err := h.store.SaveApproval(context.Background(), a); err != nil {
		h.t.Fatal(err)
	}
	h.bus.Publish(core.Event{Type: core.EventApprovalCreated, Data: map[string]any{"id": id}})
	return a
}

// TestApprovalReminder: a new ticket goes to qq (no route names the
// approval rule: the default) with action, target, requester, reason and
// the link built from public_url.
func TestApprovalReminder(t *testing.T) {
	h := newHarness(t, harnessOpts{mod: withApprovals})
	h.ticket("apr_1", core.ApprovalPending)
	deadline := time.Now().Add(5 * time.Second)
	for len(h.recv.all()) == 0 && time.Now().Before(deadline) {
		h.advance(11 * time.Second)
		time.Sleep(10 * time.Millisecond)
	}
	reqs := h.recv.wait(t, 1)
	if len(byPrefix(reqs, "/bark/")) != 0 {
		t.Fatalf("approval reminder went to bark: %+v", reqs)
	}
	text := qqText(t, byPrefix(reqs, "/qq/")[0])
	for _, want := range []string{"待审批", "停止 web", "claude-local（agent:t_ai）", "web keeps failing", "https://ops.example.test/approvals/apr_1"} {
		if !strings.Contains(text, want) {
			t.Fatalf("reminder lacks %q:\n%s", want, text)
		}
	}
}

// TestApprovalReminderRoute: a route naming the approval rule decides the
// channels.
func TestApprovalReminderRoute(t *testing.T) {
	recv := newReceiver(t)
	boot := "  - {name: boot-report, match: {rules: [boot_report]}, channels: [qq]}\n"
	cfg := strings.Replace(notifyYAML(recv.srv.URL, false, ""), boot, boot+"  - {name: approval, match: {rules: [approval]}, channels: [bark]}\n", 1)
	h := newHarness(t, harnessOpts{recv: recv, notify: cfg, mod: withApprovals})
	h.ticket("apr_2", core.ApprovalPending)
	deadline := time.Now().Add(5 * time.Second)
	for len(h.recv.all()) == 0 && time.Now().Before(deadline) {
		h.advance(11 * time.Second)
		time.Sleep(10 * time.Millisecond)
	}
	reqs := h.recv.wait(t, 1)
	if len(byPrefix(reqs, "/bark/")) != 1 || len(byPrefix(reqs, "/qq/")) != 0 {
		t.Fatalf("routed to %+v", reqs)
	}
}

// TestApprovalNightSummary (open question 1): during the quiet hours the
// reminder waits; when they end, one summary lists the tickets still
// pending (decided ones are left out).
func TestApprovalNightSummary(t *testing.T) {
	recv := newReceiver(t)
	h := newHarness(t, harnessOpts{recv: recv, notify: notifyYAML(recv.srv.URL, true, ""), mod: withApprovals,
		start: time.Date(2026, 12, 1, 23, 30, 0, 0, cst)})
	h.ticket("apr_n1", core.ApprovalPending)
	decided := h.ticket("apr_n2", core.ApprovalPending)
	// Wait until both are held.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		v, _, _ := h.store.GetAlertMeta(context.Background(), metaHeldApprovals)
		if strings.Contains(v, "apr_n2") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.advance(time.Minute)
	recv.stays(t, 0)
	decided.State = core.ApprovalRejected
	if err := h.store.SaveApproval(context.Background(), decided); err != nil {
		t.Fatal(err)
	}
	// 08:00: the summary.
	h.clock.Set(time.Date(2026, 12, 2, 8, 0, 5, 0, cst))
	h.advance(0)
	h.advance(11 * time.Second)
	reqs := recv.wait(t, 1)
	var summary string
	for _, r := range byPrefix(reqs, "/qq/") {
		if s := qqText(t, r); strings.Contains(s, "夜间待审批汇总") {
			summary = s
		}
	}
	if summary == "" || !strings.Contains(summary, "1 张") || !strings.Contains(summary, "https://ops.example.test/approvals/apr_n1") ||
		strings.Contains(summary, "apr_n2") {
		t.Fatalf("summary:\n%s\nall: %+v", summary, reqs)
	}
	// Once only.
	n := len(recv.all())
	h.advance(time.Minute)
	recv.stays(t, n)
}
