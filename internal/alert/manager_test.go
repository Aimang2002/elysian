package alert

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/events"
	"github.com/Aimang2002/operations/internal/registry"
)

func TestUnitConditions(t *testing.T) {
	warn := core.AlertRule{ID: RuleUnitDown, Severity: core.SeverityWarning}
	base := func(mod func(*registry.View)) registry.View {
		u := newFakeUnits()
		u.set("x", true, mod)
		v, _ := u.Get(uid("x"))
		return v
	}
	cases := []struct {
		name string
		cond unitCond
		view registry.View
		want bool
	}{
		{"drifted should run is down", condUnitDown, base(func(v *registry.View) {
			v.Status.Phase, v.Status.Sync, v.Status.Drift = core.PhaseFailed, core.SyncDrifted, core.DriftShouldRun
		}), true},
		{"held (paused by hand) is not down", condUnitDown, base(func(v *registry.View) {
			v.Status.Phase, v.Status.Sync, v.Status.Intent = core.PhaseStopped, core.SyncHeld, core.IntentStopped
		}), false},
		{"converging is not down", condUnitDown, base(func(v *registry.View) { v.Status.Phase, v.Status.Sync = core.PhaseStarting, core.SyncConverging }), false},
		{"missing container is not down", condUnitDown, base(func(v *registry.View) {
			v.Status.Phase, v.Status.Sync, v.Status.Drift, v.Status.ReasonCode = core.PhaseStopped, core.SyncDrifted, core.DriftShouldRun, core.ReasonContainerMissing
		}), false},
		{"missing container is missing", condMissing, base(func(v *registry.View) { v.Status.ReasonCode = core.ReasonContainerMissing }), true},
		{"missing systemd unit is missing", condMissing, base(func(v *registry.View) { v.Status.ReasonCode = core.ReasonUnitNotFound }), true},
		{"unhealthy running is not down", condUnitDown, base(func(v *registry.View) {
			v.Status.Health, v.Status.Sync, v.Status.Drift = core.HealthUnhealthy, core.SyncDrifted, core.DriftShouldRun
		}), false},
		{"unhealthy is unhealthy", condUnhealthy, base(func(v *registry.View) { v.Status.Health = core.HealthUnhealthy }), true},
		{"healthy is not unhealthy", condUnhealthy, base(nil), false},
		{"runs although stopped", condShouldStop, base(func(v *registry.View) {
			v.Status.Sync, v.Status.Drift, v.Status.Intent = core.SyncDrifted, core.DriftShouldStop, core.IntentStopped
		}), true},
		{"flapping", condFlapping, base(func(v *registry.View) { v.Status.Flapping, v.Status.RecentRestarts = true, 4 }), true},
		{"not flapping", condFlapping, base(nil), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, summary, _, _ := c.cond(warn, c.view)
			if got != c.want {
				t.Fatalf("active = %v, want %v (%s)", got, c.want, summary)
			}
			if got && summary == "" {
				t.Fatal("an active condition needs a summary")
			}
		})
	}
	// Protected and access path units are raised one level.
	for _, mod := range []func(*registry.View){
		func(v *registry.View) { v.Unit.Spec.Protected = true },
		func(v *registry.View) { v.Unit.Spec.AccessPath = true },
	} {
		if got := unitSeverity(warn, base(mod)); got != core.SeverityCritical {
			t.Fatalf("raised severity = %s", got)
		}
	}
	if got := unitSeverity(core.AlertRule{Severity: core.SeverityCritical}, base(func(v *registry.View) { v.Unit.Spec.Protected = true })); got != core.SeverityCritical {
		t.Fatalf("critical stays critical, got %s", got)
	}
}

func TestLifecycleAndNotification(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.units.set("web", false, nil)
	h.resync()
	act := h.active()
	if len(act) != 1 || act[0].State != core.AlertPending || act[0].RuleID != RuleUnitDown {
		t.Fatalf("want one pending unit_down, got %+v", act)
	}
	// The condition goes away while pending: no record at all.
	h.units.set("web", true, nil)
	h.resync()
	if n := len(h.active()); n != 0 {
		t.Fatalf("pending alert should be dropped, %d active", n)
	}
	if n := len(h.stored()); n != 0 {
		t.Fatalf("a dropped pending alert leaves no record, found %d", n)
	}

	h.units.set("web", false, nil)
	h.resync()
	h.advance(time.Minute)
	if act := h.active(); act[0].State != core.AlertPending {
		t.Fatalf("fired before its for: %+v", act[0])
	}
	h.advance(time.Minute)
	act = h.active()
	if len(act) != 1 || act[0].State != core.AlertFiring {
		t.Fatalf("want firing, got %+v", act)
	}
	id := act[0].ID
	h.recv.stays(t, 0) // coalescing window
	h.advance(10 * time.Second)
	reqs := h.recv.wait(t, 1)
	if reqs[0].Path != "/qq/send_private_msg" || reqs[0].Header.Get("Authorization") != "Bearer "+fakeNapcatToken {
		t.Fatalf("qq request: %+v", reqs[0])
	}
	text := qqText(t, reqs[0])
	for _, want := range []string{"🟠 warning · web · 应开未开", "应该运行但没有运行", "2026-12-01 12:02:00", "https://ops.example.test/units/local/process/web"} {
		if !strings.Contains(text, want) {
			t.Fatalf("message lacks %q:\n%s", want, text)
		}
	}
	h.recv.stays(t, 1) // warning goes to qq only

	h.units.set("web", true, nil)
	h.resync()
	if n := len(h.active()); n != 0 {
		t.Fatalf("resolved alert still active")
	}
	h.advance(10 * time.Second)
	reqs = h.recv.wait(t, 2)
	if text := qqText(t, reqs[1]); !strings.Contains(text, "✅ 已恢复 · web · 应开未开") {
		t.Fatalf("recovery message: %s", text)
	}
	got, err := h.store.GetAlert(context.Background(), id)
	if err != nil || got.State != core.AlertResolved || got.ResolvedAt.IsZero() || got.FiredAt.IsZero() {
		t.Fatalf("stored alert: %+v %v", got, err)
	}
	time.Sleep(50 * time.Millisecond)
	want := []string{"pending", "fired", "notified:qq", "resolved", "notified:qq(recovery)"}
	if kinds := h.timelineKinds(id); !slices.Equal(kinds, want) {
		t.Fatalf("timeline %v, want %v", kinds, want)
	}
}

func TestManagerRestartDoesNotRenotify(t *testing.T) {
	home, units, recv := t.TempDir(), newFakeUnits(), newReceiver(t)
	units.set("web", false, nil)
	units.set("db", false, nil)
	h := newHarness(t, harnessOpts{home: home, units: units, recv: recv})
	h.advance(2 * time.Minute)
	h.advance(10 * time.Second)
	recv.wait(t, 1) // both coalesced into one message
	h.stop()

	// Restart: web is still down, db recovered while the manager was away.
	// The state behind a loaded alert is not trusted during the restart
	// hold (health checks and restart history start over).
	units.set("db", true, nil)
	h2 := newHarness(t, harnessOpts{home: home, units: units, recv: recv, start: h.clock.Now().Add(time.Minute),
		mod: func(o *Options) { o.RestartHold = 2 * time.Minute }})
	if act := h2.active(); len(act) != 2 {
		t.Fatalf("both kept during the restart hold: %+v", act)
	}
	h2.advance(time.Minute)
	recv.stays(t, 1)
	h2.advance(time.Minute)
	act := h2.active()
	if len(act) != 1 || act[0].Unit.Name != "web" || act[0].State != core.AlertFiring {
		t.Fatalf("after restart: %+v", act)
	}
	h2.advance(10 * time.Second)
	reqs := recv.wait(t, 2) // only db's recovery
	if text := qqText(t, reqs[1]); !strings.Contains(text, "已恢复 · db") || strings.Contains(text, "web") {
		t.Fatalf("expected only db's recovery: %s", text)
	}
	h2.advance(10 * time.Second)
	recv.stays(t, 2)
	if st := h2.stored(core.AlertResolved); len(st) != 1 || st[0].Unit.Name != "db" {
		t.Fatalf("resolved: %+v", st)
	}
}

func TestBootGracePeriod(t *testing.T) {
	h := newHarness(t, harnessOpts{mod: func(o *Options) { o.BootSettled = false }})
	h.units.set("web", false, nil)
	h.resync()
	h.advance(2 * time.Minute)
	act := h.active()
	if len(act) != 1 || act[0].State != core.AlertFiring || act[0].Suppressed == nil || act[0].Suppressed.Code != "boot_grace" {
		t.Fatalf("want firing, held back by the boot: %+v", act)
	}
	h.advance(10 * time.Second)
	h.recv.stays(t, 0)
	h.bus.Publish(core.Event{Type: core.EventBootSettled, Data: map[string]any{"boot_id": "unknown"}})
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.advance(time.Second)
		if a := h.active(); a[0].Suppressed == nil || time.Now().After(deadline) {
			break
		}
	}
	h.advance(10 * time.Second)
	h.recv.wait(t, 1)
}

func TestDependencySuppression(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.units.set("db", false, nil)
	h.units.set("app", false, func(v *registry.View) { v.Unit.Spec.DependsOn = []core.Dependency{{Unit: "db"}} })
	h.resync()
	h.advance(2 * time.Minute)
	var app core.Alert
	for _, a := range h.active() {
		if a.Unit.Name == "app" {
			app = a
		}
	}
	if app.Suppressed == nil || app.Suppressed.Code != "dependency" || app.Suppressed.Unit != "local/process/db" {
		t.Fatalf("app should be suppressed by db: %+v", app)
	}
	h.advance(10 * time.Second)
	reqs := h.recv.wait(t, 1)
	if text := qqText(t, reqs[0]); !strings.Contains(text, "db") || strings.Contains(text, "app") {
		t.Fatalf("only db is notified: %s", text)
	}
	// db recovers, app is still down: app is notified on its own now.
	h.units.set("db", true, nil)
	h.resync()
	h.advance(time.Second)
	h.advance(10 * time.Second)
	reqs = h.recv.wait(t, 2)
	if text := qqText(t, reqs[1]); !strings.Contains(text, "app · 应开未开") || !strings.Contains(text, "已恢复 · db") {
		t.Fatalf("app fired and db recovered (merged): %s", text)
	}
}

func TestSilenceAndExpiry(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	sl, err := h.m.CreateSilence(h.ctx, core.Silence{Match: core.SilenceMatch{Rules: []string{RuleUnitDown}}, EndsAt: h.clock.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.m.CreateSilence(h.ctx, core.Silence{EndsAt: h.clock.Now().Add(time.Hour)}); !core.IsCode(err, core.CodeInvalidArgument) {
		t.Fatalf("a silence without matchers must be refused: %v", err)
	}
	h.units.set("web", false, nil)
	h.resync()
	h.advance(2 * time.Minute)
	h.advance(10 * time.Second)
	h.recv.stays(t, 0)
	if a := h.active()[0]; a.SilencedBy != sl.ID || a.State != core.AlertFiring {
		t.Fatalf("silenced but recorded: %+v", a)
	}
	h.advance(time.Hour)
	h.advance(10 * time.Second)
	h.recv.wait(t, 1)
	if a := h.active()[0]; a.SilencedBy != "" {
		t.Fatalf("silence should have lifted: %+v", a)
	}
}

func TestRemindersAndAck(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.units.set("svc", true, func(v *registry.View) { v.Status.Flapping, v.Status.RecentRestarts = true, 5 })
	h.resync() // flapping: for 0, critical
	h.advance(10 * time.Second)
	reqs := h.recv.wait(t, 2) // qq and bark
	if len(byPrefix(reqs, "/bark/")) != 1 || len(byPrefix(reqs, "/qq/")) != 1 {
		t.Fatalf("critical goes to qq and bark: %+v", reqs)
	}
	bark := byPrefix(reqs, "/bark/")[0]
	if bark.Path != "/bark/"+fakeBarkKey || !strings.Contains(bark.Body, `"level":"timeSensitive"`) {
		t.Fatalf("bark request: %+v", bark)
	}
	h.advance(29 * time.Minute)
	h.advance(10 * time.Second)
	h.recv.stays(t, 2)
	h.advance(time.Minute)
	h.advance(10 * time.Second)
	reqs = h.recv.wait(t, 4)
	if text := qqText(t, byPrefix(reqs, "/qq/")[1]); !strings.Contains(text, "仍未恢复") {
		t.Fatalf("reminder: %s", text)
	}
	a, err := h.m.Ack(h.ctx, h.active()[0].ID, "user:admin")
	if err != nil || a.State != core.AlertAcknowledged || a.AcknowledgedBy != "user:admin" {
		t.Fatalf("ack: %+v %v", a, err)
	}
	h.advance(31 * time.Minute)
	h.advance(10 * time.Second)
	h.recv.stays(t, 4)
}

func TestCoalescing(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	for _, n := range []string{"a", "b", "c"} {
		h.units.set(n, false, nil)
	}
	h.resync()
	h.advance(2 * time.Minute)
	h.advance(10 * time.Second)
	reqs := h.recv.wait(t, 1)
	h.recv.stays(t, 1)
	text := qqText(t, reqs[0])
	if !strings.Contains(text, "3 条通知") || !strings.Contains(text, "a · 应开未开") || !strings.Contains(text, "c · 应开未开") {
		t.Fatalf("merged message: %s", text)
	}
}

func TestRoutingSkipsChannelWhoseUnitIsDown(t *testing.T) {
	h := newHarness(t, harnessOpts{notify: ""})
	// Rewrite the config with qq depending on napcat.
	h.stop()
	units := newFakeUnits()
	units.set("napcat", true, nil)
	h = newHarness(t, harnessOpts{units: units, recv: h.recv, notify: notifyYAML(h.recv.srv.URL, false, ", depends_on_unit: local/process/napcat")})
	h.units.set("svc", true, func(v *registry.View) { v.Status.Flapping = true })
	h.resync()
	h.advance(10 * time.Second)
	reqs := h.recv.wait(t, 2)
	if len(byPrefix(reqs, "/qq/")) != 1 || len(byPrefix(reqs, "/bark/")) != 1 {
		t.Fatalf("both channels while napcat runs: %+v", reqs)
	}
	// NapCat stops: the next critical alert goes to bark only.
	h.units.set("napcat", true, func(v *registry.View) { v.Status.Phase = core.PhaseStopped })
	h.units.set("svc2", true, func(v *registry.View) { v.Status.Flapping = true })
	h.resync()
	h.advance(10 * time.Second)
	reqs = h.recv.wait(t, 3)
	h.recv.stays(t, 3)
	if got := reqs[2].Path; !strings.HasPrefix(got, "/bark/") {
		t.Fatalf("only bark when NapCat is down, got %s", got)
	}
	var id string
	for _, a := range h.active() {
		if a.Unit.Name == "svc2" {
			id = a.ID
		}
	}
	if kinds := h.timelineKinds(id); !slices.Contains(kinds, "channel_skipped:qq") {
		t.Fatalf("timeline should say qq was skipped: %v", kinds)
	}
	routes := h.m.Routes()
	if len(routes.Warnings) != 1 || routes.Warnings[0].Code != "critical_single_channel" || routes.Warnings[0].Available != 1 {
		t.Fatalf("critical route with one available channel must warn: %+v", routes.Warnings)
	}
}

func TestQuietHoursAndDigest(t *testing.T) {
	recv := newReceiver(t)
	h := newHarness(t, harnessOpts{recv: recv, notify: notifyYAML(recv.srv.URL, true, ""),
		start: time.Date(2026, 12, 1, 23, 30, 0, 0, cst)})
	h.units.set("web", false, nil)
	h.units.set("svc", true, func(v *registry.View) { v.Status.Flapping = true })
	h.resync()
	h.advance(2 * time.Minute)
	h.advance(10 * time.Second)
	reqs := recv.wait(t, 2) // the critical one, on qq and bark
	recv.stays(t, 2)
	for _, r := range reqs {
		if strings.Contains(r.Body, "web") {
			t.Fatalf("warning sent during quiet hours: %s", r.Body)
		}
	}
	// svc is acknowledged (no reminders); web recovers at night; the
	// digest at 08:00 tells.
	for _, a := range h.active() {
		if a.Unit.Name == "svc" {
			if _, err := h.m.Ack(h.ctx, a.ID, "user:admin"); err != nil {
				t.Fatal(err)
			}
		}
	}
	h.units.set("web", true, nil)
	h.resync()
	h.clock.Set(time.Date(2026, 12, 2, 8, 0, 1, 0, cst))
	h.advance(0)
	h.advance(10 * time.Second)
	reqs = recv.wait(t, 3)
	recv.stays(t, 3)
	text := qqText(t, reqs[2])
	if !strings.Contains(text, "夜间汇总") || !strings.Contains(text, "web · 应开未开：已恢复") || strings.Contains(text, "svc") {
		t.Fatalf("digest: %s", text)
	}
	// Only once.
	h.advance(time.Hour)
	recv.stays(t, 3)
}

func TestBootReport(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	ctx := context.Background()
	start := h.clock.Now().Add(-90 * time.Second)
	sim := core.BootSession{ID: "sim-1", StartedAt: start, DetectedAt: start, SettledAt: h.clock.Now(), Simulated: true,
		Summary: &core.BootSummary{Total: 2, Ready: 2, DurationSeconds: 60}}
	if err := h.store.SaveBoot(ctx, sim); err != nil {
		t.Fatal(err)
	}
	h.bus.Publish(core.Event{Type: core.EventBootSettled, Data: map[string]any{"boot_id": "sim-1"}})
	deadline := time.Now().Add(5 * time.Second)
	for len(recv(h)) == 0 && time.Now().Before(deadline) {
		h.advance(10 * time.Second)
	}
	reqs := h.recv.wait(t, 1)
	text := qqText(t, reqs[0])
	for _, want := range []string{"开机完成 · 全部 2 个服务就绪（模拟）", "【模拟】", "就绪 2/2", "耗时 1 分钟"} {
		if !strings.Contains(text, want) {
			t.Fatalf("report lacks %q: %s", want, text)
		}
	}
	h.recv.stays(t, 1) // info: qq only

	// A boot with a unit that did not become ready: boot_not_ready, critical.
	h.units.set("slow", false, nil)
	bad := core.BootSession{ID: "sim-2", StartedAt: h.clock.Now(), DetectedAt: h.clock.Now(), SettledAt: h.clock.Now().Add(time.Minute), Simulated: true,
		Summary: &core.BootSummary{Total: 2, Ready: 1, NotReady: 1, DurationSeconds: 60},
		Units: []core.BootUnit{{Unit: uid("ok"), Outcome: "ready"},
			{Unit: uid("slow"), Outcome: "failed", ReasonCode: core.BootStartFailed, ReasonParams: map[string]string{"detail": "exit 1"}}}}
	if err := h.store.SaveBoot(ctx, bad); err != nil {
		t.Fatal(err)
	}
	if err := h.store.SaveBootUnit(ctx, "sim-2", bad.Units[0]); err != nil {
		t.Fatal(err)
	}
	if err := h.store.SaveBootUnit(ctx, "sim-2", bad.Units[1]); err != nil {
		t.Fatal(err)
	}
	h.resync()
	var boot core.Alert
	for _, a := range h.active() {
		if a.RuleID == RuleBootNotReady {
			boot = a
		}
	}
	if boot.State != core.AlertFiring || boot.Severity != core.SeverityCritical || boot.Target != "sim-2" {
		t.Fatalf("boot_not_ready: %+v", boot)
	}
	h.advance(10 * time.Second)
	reqs = h.recv.wait(t, 3)
	var found bool
	for _, r := range byPrefix(reqs[1:], "/qq/") {
		text := qqText(t, r)
		if strings.Contains(text, "🔴 critical · 开机（模拟） · 开机未就绪") && strings.Contains(text, "slow：启动失败（exit 1）") {
			found = true
		}
	}
	if !found {
		t.Fatalf("boot_not_ready message not found: %+v", reqs)
	}
}

func recv(h *harness) []request { return h.recv.all() }

func TestRetriesAndFailures(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	sub := h.bus.Subscribe("test", 64, events.TypeFilter(core.EventNotifyFailed))
	defer sub.Close()
	h.recv.setFail(2) // two failures, then success
	h.units.set("web", false, nil)
	h.resync()
	h.advance(2 * time.Minute)
	h.advance(10 * time.Second)
	h.recv.wait(t, 3)
	id := h.active()[0].ID
	time.Sleep(50 * time.Millisecond)
	if kinds := h.timelineKinds(id); !slices.Contains(kinds, "notified:qq") {
		t.Fatalf("retried delivery should succeed: %v", kinds)
	}
	// Always failing: four attempts (one plus three retries), then notify.failed.
	h.recv.setFail(100)
	h.units.set("db", false, nil)
	h.resync()
	h.advance(2 * time.Minute)
	h.advance(10 * time.Second)
	h.recv.wait(t, 7)
	select {
	case ev := <-sub.C():
		if ev.Data["channel"] != "qq" || strings.Contains(ev.Data["error"].(string), fakeNapcatToken) {
			t.Fatalf("notify.failed: %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no notify.failed event")
	}
	h.recv.stays(t, 7)
	ch := h.m.Channels()
	for _, c := range ch.Channels {
		if c.Name == "qq" && (c.Status.LastOK || c.Status.ConsecutiveFailures != 1 || c.Status.LastError == "") {
			t.Fatalf("qq status after a failed delivery: %+v", c.Status)
		}
	}
}

func TestManagerRestartedIsOneShot(t *testing.T) {
	h := newHarness(t, harnessOpts{mod: func(o *Options) { o.NewBoot, o.UncleanShutdown = false, true }})
	act := h.active()
	if len(act) != 1 || act[0].RuleID != RuleManagerRestarted || act[0].State != core.AlertFiring {
		t.Fatalf("manager_restarted: %+v", act)
	}
	h.advance(10 * time.Second)
	h.recv.wait(t, 1)
	if _, err := h.m.Ack(h.ctx, act[0].ID, "user:admin"); err != nil {
		t.Fatal(err)
	}
	if n := len(h.active()); n != 0 {
		t.Fatalf("acknowledging a one-shot alert resolves it")
	}
	h.advance(10 * time.Second)
	h.recv.stays(t, 1) // no recovery message
	// A clean restart (or a new boot) raises nothing.
	h2 := newHarness(t, harnessOpts{mod: func(o *Options) { o.NewBoot, o.UncleanShutdown = true, true }})
	if n := len(h2.active()); n != 0 {
		t.Fatalf("a new boot is reported by the boot report, not manager_restarted")
	}
}

type fakeDisk struct{ pct float64 }

func (d *fakeDisk) Disk(paths []string) []core.DiskUsage {
	return []core.DiskUsage{{Path: paths[0], TotalBytes: 100 << 30, UsedBytes: uint64(d.pct) << 30, Percent: d.pct}}
}

func TestDiskUsage(t *testing.T) {
	disk := &fakeDisk{pct: 50}
	h := newHarness(t, harnessOpts{mod: func(o *Options) { o.Disk = disk }})
	if n := len(h.active()); n != 0 {
		t.Fatal("50% is fine")
	}
	disk.pct = 92
	h.resync()
	act := h.active()
	if len(act) != 1 || act[0].Severity != core.SeverityWarning || act[0].State != core.AlertFiring || act[0].Target != "/" {
		t.Fatalf("92%%: %+v", act)
	}
	disk.pct = 96
	h.resync()
	if a := h.active()[0]; a.Severity != core.SeverityCritical {
		t.Fatalf("96%% is critical: %+v", a)
	}
	disk.pct = 40
	h.resync()
	if n := len(h.active()); n != 0 {
		t.Fatal("recovered")
	}
}

func TestAccessPathDegraded(t *testing.T) {
	frpc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"tcp":[{"name":"ssh","status":"running"},{"name":"samba","status":"start error"}]}`)
	}))
	defer frpc.Close()
	h := newHarness(t, harnessOpts{})
	h.units.set("frpc", true, func(v *registry.View) {
		v.Unit.Spec.AccessPath = true
		v.Unit.Spec.AccessCheck = &core.AccessCheck{HTTP: frpc.URL, Expect: "frp_all_running"}
	})
	h.units.set("tunnel", true, func(v *registry.View) { v.Unit.Spec.AccessPath = true })
	h.m.probeAccess(h.ctx)
	act := h.active()
	if len(act) != 1 || act[0].Unit.Name != "frpc" || act[0].State != core.AlertPending || !strings.Contains(act[0].Summary, "samba") {
		t.Fatalf("samba down: %+v", act)
	}
	// Ignoring samba clears it.
	if _, err := h.m.PutRule(h.ctx, RuleAccessPathDegraded, RuleOverride{Params: map[string]any{"ignore_proxies": []any{"samba"}}}); err != nil {
		t.Fatal(err)
	}
	h.m.probeAccess(h.ctx)
	if n := len(h.active()); n != 0 {
		t.Fatalf("ignored proxy still alerts: %+v", h.active())
	}
	// Without access_check: not running is degraded.
	h.units.set("tunnel", true, func(v *registry.View) { v.Unit.Spec.AccessPath = true; v.Status.Phase = core.PhaseStopped })
	h.resync()
	act = h.active()
	if len(act) != 1 || act[0].Unit.Name != "tunnel" || act[0].Severity != core.SeverityCritical {
		t.Fatalf("stopped tunnel: %+v", act)
	}
	data, _ := json.Marshal(h.m.Rules())
	if !strings.Contains(string(data), `"samba"`) {
		t.Fatalf("rules view lacks the override: %s", data)
	}
}

func TestRuleOverridesPersist(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	off := false
	r, err := h.m.PutRule(h.ctx, RuleUnitDown, RuleOverride{Enabled: &off})
	if err != nil || r.Enabled {
		t.Fatalf("disable: %+v %v", r, err)
	}
	if _, err := h.m.PutRule(h.ctx, RuleUnitDown, RuleOverride{Severity: "fatal"}); !core.IsCode(err, core.CodeInvalidArgument) {
		t.Fatalf("bad severity: %v", err)
	}
	if _, err := h.m.PutRule(h.ctx, "no_such_rule", RuleOverride{Enabled: &off}); !core.IsCode(err, core.CodeNotFound) {
		t.Fatalf("unknown rule: %v", err)
	}
	h.units.set("web", false, nil)
	h.resync()
	if n := len(h.active()); n != 0 {
		t.Fatal("disabled rule must not alert")
	}
	rules, problems := loadRules(h.home)
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	for _, r := range rules {
		if r.ID == RuleUnitDown && r.Enabled {
			t.Fatal("override not persisted")
		}
	}
}

func TestQuietWindow(t *testing.T) {
	q := QuietHours{Enabled: true, Start: "23:00", End: "08:00"}
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, cst) }
	cases := []struct {
		now      time.Time
		in       bool
		from, to time.Time
	}{
		{at(1, 23, 30), true, at(1, 23, 0), at(2, 8, 0)},
		{at(2, 7, 59), true, at(1, 23, 0), at(2, 8, 0)},
		{at(2, 8, 0), false, at(1, 23, 0), at(2, 8, 0)},
		{at(2, 22, 0), false, at(1, 23, 0), at(2, 8, 0)},
	}
	for _, c := range cases {
		from, to, in, ok := quietWindow(q, c.now)
		if !ok || in != c.in || !from.Equal(c.from) || !to.Equal(c.to) {
			t.Fatalf("%v: got %v %v in=%v", c.now, from, to, in)
		}
	}
	day := QuietHours{Enabled: true, Start: "12:00", End: "14:00"}
	if _, _, in, _ := quietWindow(day, at(1, 13, 0)); !in {
		t.Fatal("same-day window")
	}
}
