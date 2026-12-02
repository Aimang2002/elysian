package alert

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/registry"
)

// fakeJobs records submissions and the principal they came with.
type fakeJobs struct {
	mu   sync.Mutex
	reqs []core.JobRequest
	who  []core.Principal
	err  error
	n    int
}

func (f *fakeJobs) Submit(ctx context.Context, req core.JobRequest) (*core.Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, _ := core.PrincipalFrom(ctx)
	f.reqs, f.who = append(f.reqs, req), append(f.who, p)
	if f.err != nil {
		return nil, f.err
	}
	f.n++
	return &core.Job{ID: fmt.Sprintf("j_%d", f.n), Action: req.Action, Targets: req.Targets, State: core.JobQueued}, nil
}

func (f *fakeJobs) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

func runbookYAML(enabled bool, unit string, attempts int) string {
	return fmt.Sprintf(`runbooks:
  - name: restart-once
    rules: [unit_down]
    units: [%s]
    actions:
      - {action: restart, max_attempts: %d, wait_before: 1m}
    cooldown: 1m
    enabled: %v
`, unit, attempts, enabled)
}

func remHarness(t *testing.T, enabled bool, attempts int, mod func(*registry.View)) (*harness, *fakeJobs) {
	t.Helper()
	recv := newReceiver(t)
	jobs := &fakeJobs{}
	reg := core.NewRegistry[core.Responder]("responder")
	for _, r := range BuiltinResponders() {
		_ = reg.Register(r.Kind(), r)
	}
	h := newHarness(t, harnessOpts{recv: recv, notify: notifyYAML(recv.srv.URL, false, "") + runbookYAML(enabled, "local/process/web", attempts),
		mod: func(o *Options) { o.Jobs, o.Responders = jobs, reg }})
	h.units.set("web", false, mod)
	h.resync()
	h.advance(2 * time.Minute) // unit_down fires
	firing := false
	for _, a := range h.active() {
		firing = firing || (a.RuleID == RuleUnitDown && a.State == core.AlertFiring)
	}
	if !firing {
		t.Fatalf("want unit_down firing, got %+v", h.active())
	}
	return h, jobs
}

func (h *harness) finish(jobID string, state core.JobState) {
	h.t.Helper()
	h.bus.Publish(core.Event{Type: core.EventJobFinished, JobID: jobID, Data: map[string]any{"state": string(state)}})
	// The loop handles events in order: a no-op operation after it means
	// it was processed once the bus delivered it.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_ = h.m.do(h.ctx, func(time.Time) {})
		if v, ok, _ := h.store.GetAlertMeta(context.Background(), metaRunbookRun+"restart-once"); ok && strings.Contains(v, `"result":"`+map[core.JobState]string{core.JobSucceeded: "succeeded", core.JobFailed: "failed"}[state]) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.t.Fatalf("job.finished %s not handled", jobID)
}

func qqTexts(t *testing.T, r *receiver) string {
	var all []string
	for _, q := range byPrefix(r.all(), "/qq/") {
		all = append(all, qqText(t, q))
	}
	return strings.Join(all, "\n---\n")
}

// TestRunbookOff: runbooks are off by default; nothing is submitted.
func TestRunbookOff(t *testing.T) {
	if len(DefaultNotifyConfig().Runbooks) == 0 {
		t.Fatal("no default runbook")
	}
	for _, b := range DefaultNotifyConfig().Runbooks {
		if b.Enabled {
			t.Fatalf("default runbook %s is enabled", b.Name)
		}
	}
	h, jobs := remHarness(t, false, 1, nil)
	h.advance(5 * time.Minute)
	if jobs.count() != 0 {
		t.Fatalf("a disabled runbook acted: %+v", jobs.reqs)
	}
}

// TestRunbookRestartOnce: the attempt waits wait_before, runs as
// system:alert/unit_down limited to the unit, lands on the timeline and is
// notified; after it the alert resolves and nothing else happens.
func TestRunbookRestartOnce(t *testing.T) {
	h, jobs := remHarness(t, true, 1, nil)
	id := h.active()[0].ID
	h.advance(30 * time.Second)
	if jobs.count() != 0 {
		t.Fatal("acted before wait_before")
	}
	h.advance(31 * time.Second)
	if jobs.count() != 1 {
		t.Fatalf("submissions %d", jobs.count())
	}
	req, who := jobs.reqs[0], jobs.who[0]
	if req.Action != core.ActionRestart || len(req.Targets) != 1 || req.Targets[0] != uid("web") || req.ReasonCode != core.ReasonRemediation ||
		req.ReasonParams["attempt"] != "1" || req.ReasonParams["runbook"] != "restart-once" {
		t.Fatalf("request %+v", req)
	}
	if who.String() != "system:alert/unit_down" || len(who.Statements) != 1 || who.Statements[0].Resources.Units[0] != "local/process/web" ||
		who.Statements[0].Permissions[0] != core.PermUnitsControl || who.Statements[0].Conditions.CooldownPerUnit.D() != time.Minute {
		t.Fatalf("principal %+v", who)
	}
	h.advance(11 * time.Second) // coalescing
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(qqTexts(t, h.recv), "自动重启（第 1 次，共 1 次）") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if text := qqTexts(t, h.recv); !strings.Contains(text, "自动重启（第 1 次，共 1 次）") {
		t.Fatalf("notice:\n%s", text)
	}
	kinds := strings.Join(h.timelineKinds(id), ",")
	if !strings.Contains(kinds, core.TimelineRemediation) {
		t.Fatalf("timeline %s", kinds)
	}
	h.finish("j_1", core.JobSucceeded)
	h.units.set("web", true, nil)
	h.resync()
	h.advance(10 * time.Minute)
	if jobs.count() != 1 || len(h.active()) != 0 {
		t.Fatalf("after recovery: %d submissions, active %+v", jobs.count(), h.active())
	}
	runs := h.m.LastRuns(context.Background(), []string{"restart-once"})
	if runs["restart-once"].Result != "succeeded" {
		t.Fatalf("last run %+v", runs)
	}
}

// TestRunbookExhausted: the attempts are used up and the alert still
// fires: a critical "自动处置未能恢复", and no further attempt.
func TestRunbookExhausted(t *testing.T) {
	h, jobs := remHarness(t, true, 2, nil)
	id := h.active()[0].ID
	h.advance(61 * time.Second)
	h.finish("j_1", core.JobSucceeded)
	h.advance(61 * time.Second) // the second attempt (cooldown 1m)
	if jobs.count() != 2 || jobs.reqs[1].ReasonParams["attempt"] != "2" {
		t.Fatalf("second attempt: %+v", jobs.reqs)
	}
	h.finish("j_2", core.JobSucceeded)
	h.advance(61 * time.Second) // the verdict
	h.advance(11 * time.Second)
	kinds := strings.Join(h.timelineKinds(id), ",")
	if !strings.Contains(kinds, core.TimelineRemediationExhausted) {
		t.Fatalf("timeline %s", kinds)
	}
	requireActor(t, h, id, core.TimelineRemediationExhausted, "unit_down")
	// Deliveries run on their own goroutines: wait for both channels.
	deadline := time.Now().Add(3 * time.Second)
	for (!strings.Contains(qqTexts(t, h.recv), "自动处置未能恢复") || len(byPrefix(h.recv.all(), "/bark/")) == 0) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if text := qqTexts(t, h.recv); !strings.Contains(text, "critical") || !strings.Contains(text, "自动处置未能恢复") {
		t.Fatalf("critical notice missing:\n%s", text)
	}
	if bark := byPrefix(h.recv.all(), "/bark/"); len(bark) == 0 {
		t.Fatal("the critical notice did not go to the critical route (bark)")
	}
	h.advance(10 * time.Minute)
	if jobs.count() != 2 {
		t.Fatalf("acted after exhaustion: %d", jobs.count())
	}
}

// TestRunbookFailedAndRefused: a failed action is "未能恢复"; a refusal
// (automation paused) stops the runbook with the reason on the timeline;
// an access path unit and an acknowledged alert are never acted on.
// requireActor checks that every entry of kind on the alert names the
// rule: system:alert/<rule>, never a bare system:alert/.
func requireActor(t *testing.T, h *harness, alertID, kind, rule string) {
	t.Helper()
	tl, _ := h.store.AlertTimeline(context.Background(), alertID)
	n := 0
	for _, e := range tl {
		if e.Kind == kind {
			n++
			if e.Actor != "system:alert/"+rule {
				t.Fatalf("%s actor %q, want system:alert/%s", kind, e.Actor, rule)
			}
		}
	}
	if n == 0 {
		t.Fatalf("no %s entry: %+v", kind, tl)
	}
}

func TestRunbookFailedAndRefused(t *testing.T) {
	t.Run("failed", func(t *testing.T) {
		h, jobs := remHarness(t, true, 3, nil)
		id := h.active()[0].ID
		h.advance(61 * time.Second)
		h.finish("j_1", core.JobFailed)
		h.advance(5 * time.Minute)
		if jobs.count() != 1 || !strings.Contains(strings.Join(h.timelineKinds(id), ","), core.TimelineRemediationFailed) {
			t.Fatalf("after failure: %d, %v", jobs.count(), h.timelineKinds(id))
		}
		requireActor(t, h, id, core.TimelineRemediation, "unit_down")
		requireActor(t, h, id, core.TimelineRemediationFailed, "unit_down")
	})
	t.Run("refused", func(t *testing.T) {
		h, jobs := remHarness(t, true, 3, nil)
		jobs.err = core.NewError(core.CodePolicyDenied, "paused").WithDetail("reason_code", core.ReasonAutomationPaused)
		id := h.active()[0].ID
		h.advance(61 * time.Second)
		h.advance(5 * time.Minute)
		tl, _ := h.store.AlertTimeline(context.Background(), id)
		found := false
		for _, e := range tl {
			if e.Kind == core.TimelineRemediationRefused && strings.HasSuffix(e.Detail, "|"+core.ReasonAutomationPaused) {
				found = true
			}
		}
		if !found || jobs.count() != 1 {
			t.Fatalf("refusal: %d %+v", jobs.count(), tl)
		}
		requireActor(t, h, id, core.TimelineRemediationRefused, "unit_down")
	})
	t.Run("access path", func(t *testing.T) {
		h, jobs := remHarness(t, true, 1, func(v *registry.View) { v.Unit.Spec.AccessPath = true })
		h.advance(5 * time.Minute)
		if jobs.count() != 0 {
			t.Fatal("acted on an access path unit")
		}
	})
	t.Run("acknowledged", func(t *testing.T) {
		h, jobs := remHarness(t, true, 1, nil)
		if _, err := h.m.Ack(h.ctx, h.active()[0].ID, "user:u"); err != nil {
			t.Fatal(err)
		}
		h.advance(5 * time.Minute)
		if jobs.count() != 0 {
			t.Fatal("acted on an acknowledged alert")
		}
	})
}

// TestRunbookToggle: PUT enables a runbook in notify.yaml.
func TestRunbookToggle(t *testing.T) {
	h, _ := remHarness(t, false, 1, nil)
	v, err := h.m.SetRunbookEnabled(h.ctx, "restart-once", true)
	if err != nil || !v.Enabled {
		t.Fatalf("%+v %v", v, err)
	}
	cfg, err := loadNotifyConfig(h.home)
	if err != nil || !cfg.Runbooks[0].Enabled {
		t.Fatalf("saved %+v %v", cfg.Runbooks, err)
	}
	if _, err := h.m.SetRunbookEnabled(h.ctx, "nope", true); !core.IsCode(err, core.CodeNotFound) {
		t.Fatalf("unknown runbook: %v", err)
	}
	for _, bad := range []Runbook{
		{Name: "x", Rules: []string{"unit_down"}, Actions: []RunbookAction{{Action: "stop"}}},
		{Name: "x", Rules: []string{"unit_down"}, Actions: []RunbookAction{{Action: "restart", MaxAttempts: 9}}},
		{Name: "x", Actions: []RunbookAction{{Action: "restart"}}},
		{Name: "x", Rules: []string{"unit_down"}, Units: []string{"web"}, Actions: []RunbookAction{{Action: "restart"}}},
	} {
		if err := validateRunbooks([]Runbook{bad}); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

// TestRunbookEpisode: an action that resolves the alert for a moment does
// not reset the count: a new alert on the same unit within the episode
// window finds the attempts used up and reports "未能恢复" instead of
// acting again.
func TestRunbookEpisode(t *testing.T) {
	h, jobs := remHarness(t, true, 1, nil)
	h.advance(61 * time.Second)
	h.finish("j_1", core.JobSucceeded)
	h.units.set("web", true, nil) // recovered for a moment
	h.resync()
	h.advance(time.Second)
	h.units.set("web", false, nil) // and down again
	h.resync()
	h.advance(2 * time.Minute) // a new unit_down fires
	var id string
	for _, a := range h.active() {
		if a.RuleID == RuleUnitDown && a.State == core.AlertFiring {
			id = a.ID
		}
	}
	if id == "" {
		t.Fatalf("no new alert: %+v", h.active())
	}
	h.advance(5 * time.Minute)
	if jobs.count() != 1 {
		t.Fatalf("acted again within the episode: %d", jobs.count())
	}
	if !strings.Contains(strings.Join(h.timelineKinds(id), ","), core.TimelineRemediationExhausted) {
		t.Fatalf("timeline %v", h.timelineKinds(id))
	}
	runs := h.m.LastRuns(context.Background(), []string{"restart-once"})
	if r := runs["restart-once"]; r.Result != "exhausted" || r.Unit != "local/process/web" {
		t.Fatalf("last run %+v", r)
	}
}
