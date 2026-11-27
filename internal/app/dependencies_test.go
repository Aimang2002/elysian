package app

import (
	"context"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/provider/docker/dockertest"
	"github.com/Aimang2002/operations/internal/provider/systemd/systemdtest"
)

// TestRepairWaitsForDependencyAcrossProviders: a process unit depending
// on a docker container (by full id) is not repaired while the container
// is stopped; it says what it waits for, and is repaired once the
// container runs (SPEC-0005 A2).
func TestRepairWaitsForDependencyAcrossProviders(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	h, d := startDocker(t, home)
	d.Add(dockertest.Container{Name: "db", Status: "exited", RestartPolicy: "no"})
	writeUnit(t, home, "db", dockerUnit("db", false))
	h.waitDocker("db", "observed", func(s core.Status) bool { return s.Phase == core.PhaseExited })
	writeUnit(t, home, "api", processUnit(t, true, "  depends_on: [local/docker/db]\n"))
	h.waitStatus("api", "waiting", func(s core.Status) bool { return s.WaitingFor == "db" && s.Sync == core.SyncDrifted })
	time.Sleep(time.Second)
	if v, _ := h.app.Units.Get(h.id("api")); v.Status.Phase != core.PhaseStopped || v.Status.WaitingFor != "db" {
		t.Fatalf("repaired before its dependency ran: %+v", v.Status)
	}
	if j := h.job(core.ActionStart, dockerID("db")); j.State != core.JobSucceeded {
		t.Fatalf("start db %+v", j)
	}
	h.waitStatus("api", "repaired", func(s core.Status) bool { return s.Phase == core.PhaseRunning && s.WaitingFor == "" })
}

// TestRepairFollowsDependencyOrder: a drifted chain is repaired
// dependency first.
func TestRepairFollowsDependencyOrder(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	h := startCfg(t, home, "boot-1", time.Second, 2*time.Second, false, nil)
	h.waitSettled("boot-1")
	writeUnit(t, home, "low", processUnit(t, true, ""))
	writeUnit(t, home, "high", processUnit(t, true, "  depends_on: [low]\n"))
	high := h.waitStatus("high", "running", func(s core.Status) bool { return s.Phase == core.PhaseRunning })
	low := h.waitStatus("low", "running", func(s core.Status) bool { return s.Phase == core.PhaseRunning })
	if high.StartedAt.Before(low.StartedAt) {
		t.Fatalf("high started at %v, before its dependency (%v)", high.StartedAt, low.StartedAt)
	}
}

// TestImmutableFieldsDocker / Systemd: the fields that name the managed
// object cannot change through unit.apply.
func TestImmutableFieldsDocker(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	h, d := startDocker(t, home)
	d.Add(dockertest.Container{Name: "web", Status: "running", RestartPolicy: "no"})
	d.Add(dockertest.Container{Name: "other", Status: "running", RestartPolicy: "no"})
	mk := func(container string) core.Unit {
		return core.Unit{APIVersion: core.APIVersion, Kind: core.KindUnit, Metadata: core.Metadata{Name: "web", Title: container},
			Spec: core.Spec{Provider: "docker", Config: map[string]any{"docker": map[string]any{"container": container}}}}
	}
	assertImmutable(t, h, mk("web"), mk("other"), "spec.docker.container")
	// Other fields still change.
	u := mk("web")
	u.Metadata.Title = "renamed"
	applyOK(t, h, u)
}

func TestImmutableFieldsSystemd(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	h, f := startSystemd(t, home, "boot-1")
	f.User.Add(systemdtest.Unit{Name: "a.service", ActiveState: "active", FragmentPath: f.UnitFile("a.service")})
	mk := func(scope, unit string) core.Unit {
		return core.Unit{APIVersion: core.APIVersion, Kind: core.KindUnit, Metadata: core.Metadata{Name: "a"},
			Spec: core.Spec{Provider: "systemd", Config: map[string]any{"systemd": map[string]any{"scope": scope, "unit": unit}}}}
	}
	assertImmutable(t, h, mk("user", "a.service"), mk("user", "b.service"), "spec.systemd.unit")
	ctx := core.WithPrincipal(context.Background(), admin)
	u := mk("system", "a.service")
	if _, err := h.app.Jobs.Submit(ctx, core.JobRequest{Action: core.ActionApply, Spec: &u}); !isImmutable(err, "spec.systemd.scope") {
		t.Fatalf("scope change: %v", err)
	}
}

func isImmutable(err error, field string) bool {
	ce := core.AsError(err)
	return ce != nil && ce.Code == core.CodeInvalidArgument && ce.Details["reason"] == "immutable_field" && ce.Details["field"] == field
}

func applyOK(t *testing.T, h *harness, u core.Unit) {
	t.Helper()
	ctx := core.WithPrincipal(context.Background(), admin)
	j, err := h.app.Jobs.Submit(ctx, core.JobRequest{Action: core.ActionApply, Spec: &u})
	if err != nil {
		t.Fatal(err)
	}
	if j = h.waitJob(j.ID); j.State != core.JobSucceeded {
		t.Fatalf("apply %+v", j)
	}
}

func assertImmutable(t *testing.T, h *harness, before, after core.Unit, field string) {
	t.Helper()
	applyOK(t, h, before)
	ctx := core.WithPrincipal(context.Background(), admin)
	if _, err := h.app.Jobs.Submit(ctx, core.JobRequest{Action: core.ActionApply, Spec: &after, DryRun: true}); !isImmutable(err, field) {
		t.Fatalf("changing %s: %v", field, err)
	}
	if _, err := h.app.Jobs.Submit(ctx, core.JobRequest{Action: core.ActionApply, Spec: &after}); !isImmutable(err, field) {
		t.Fatalf("changing %s: %v", field, err)
	}
}
