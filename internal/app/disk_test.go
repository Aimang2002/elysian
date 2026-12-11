package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/alert"
	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/store/sqlite"
)

// statfsFixture writes a host.statfs_file whose only file system has
// avail bytes available out of 20 GiB.
func statfsFixture(t *testing.T, avail uint64) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "statfs")
	total := uint64(20 << 30)
	if err := os.WriteFile(f, []byte(fmt.Sprintf("/ %d %d %d\n", total, total-avail, avail)), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

// hostMinutes counts the stored host minutes of a stopped manager.
func hostMinutes(t *testing.T, home string) int {
	t.Helper()
	st, err := sqlite.Open(context.Background(), filepath.Join(home, "data", "ops.db"), core.SystemClock{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m, err := st.HostMinutes(context.Background(), time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return len(m)
}

// TestDataDiskLow (SPEC-0013 A5): with less than 1 GiB left on the data
// disk the resource history is not written and data_disk_low fires as
// critical; with room the same run writes it.
func TestDataDiskLow(t *testing.T) {
	for _, c := range []struct {
		name  string
		avail uint64
		level core.StorageLevel
	}{{"low", 600 << 20, core.StorageLow}, {"room", 10 << 30, core.StorageOK}} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			fixtureFile := statfsFixture(t, c.avail)
			h := startOpts(t, home, "boot-1", time.Second, 3*time.Second, false, func(cfg *config.Config) {
				cfg.Host.StatfsFile = fixtureFile
			}, func(o *Options) {
				o.Alert = alert.Options{StartupDelay: -1, ResyncInterval: 100 * time.Millisecond, Tick: 50 * time.Millisecond}
			})
			if st := h.app.Storage.StorageStatus(); st.Level != c.level || !st.Known || st.Path != filepath.Join(home, "data") {
				t.Fatalf("storage %+v", st)
			}
			// A sample makes a minute; the manager writes it when it stops.
			deadline := time.Now().Add(10 * time.Second)
			for h.app.Host.Snapshot().Time.IsZero() && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
			}
			var firing *core.Alert
			for time.Now().Before(deadline) {
				as, err := h.app.State.ListAlerts(context.Background(), core.AlertQuery{Rules: []string{alert.RuleDataDiskLow}})
				if err != nil {
					t.Fatal(err)
				}
				if len(as) > 0 {
					firing = &as[0]
					break
				}
				if c.level == core.StorageOK && time.Now().After(deadline.Add(-8*time.Second)) {
					break // two seconds of resyncs without an alert
				}
				time.Sleep(20 * time.Millisecond)
			}
			switch {
			case c.level == core.StorageOK && firing != nil:
				t.Fatalf("alert with room on the disk: %+v", firing)
			case c.level != core.StorageOK && (firing == nil || firing.Severity != core.SeverityCritical || firing.State != core.AlertFiring):
				t.Fatalf("no critical data_disk_low: %+v", firing)
			}
			h.stop()
			n := hostMinutes(t, home)
			if c.level == core.StorageOK && n == 0 {
				t.Fatal("no host minute written with room on the disk")
			}
			if c.level != core.StorageOK && n != 0 {
				t.Fatalf("%d host minutes written on a low disk", n)
			}
		})
	}
}

// TestWriteFailuresKeepPanelUp (SPEC-0013 A5): while the database refuses
// every write the manager keeps running and answering; jobs fail to be
// recorded and are refused; once writes work again everything goes on.
func TestWriteFailuresKeepPanelUp(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	writeUnit(t, home, "svc", processUnit(t, true, ""))
	h := start(t, home, "boot-1")
	h.waitStatus("svc", "running", func(s core.Status) bool { return s.Phase == core.PhaseRunning })
	ctx := context.Background()
	if err := h.app.State.SetQueryOnly(ctx, true); err != nil {
		t.Fatal(err)
	}
	_, err := h.app.Jobs.Submit(core.WithPrincipal(ctx, admin), core.JobRequest{Action: core.ActionStop, Targets: []core.UnitID{h.id("svc")}, Reason: "t"})
	if err == nil {
		t.Fatal("a job was accepted although it could not be recorded")
	}
	// Loops keep writing (events, host minutes, alerts, retention) and
	// failing for a while.
	time.Sleep(2500 * time.Millisecond)
	select {
	case err := <-h.done:
		t.Fatalf("manager exited: %v", err)
	default:
	}
	if v, ok := h.app.Units.Get(h.id("svc")); !ok || v.Status.Phase != core.PhaseRunning {
		t.Fatalf("unit %+v", v.Status)
	}
	if err := h.app.State.SetQueryOnly(ctx, false); err != nil {
		t.Fatal(err)
	}
	if j := h.submit(core.ActionStop, "t", "svc"); j.State != core.JobSucceeded {
		t.Fatalf("job after writes came back: %+v", j)
	}
}
