package process

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/logs"
	"github.com/Aimang2002/operations/internal/procfs"
	"github.com/Aimang2002/operations/internal/provider/process/runner"
	"github.com/Aimang2002/operations/internal/provider/process/runner/native"
	"github.com/Aimang2002/operations/internal/provider/process/runtime"
)

func writeFile(p, content string) error { return os.WriteFile(p, []byte(content), 0o644) }

func fixturePath(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs("../../../testdata/fixtures/service.sh")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

type env struct {
	t    *testing.T
	home string
}

func newEnv(t *testing.T) *env {
	return &env{t: t, home: t.TempDir()}
}

func (e *env) provider(opts ...native.Option) *Provider {
	e.t.Helper()
	runners := runner.NewRegistry()
	_ = runners.Register(native.Name, native.New(core.SystemClock{}, append([]native.Option{native.WithPollInterval(50 * time.Millisecond)}, opts...)...))
	p, err := New(Options{
		RunDir: filepath.Join(e.home, "run"), LogsDir: filepath.Join(e.home, "logs"), HomeDir: e.home,
		Runners: runners, Runtimes: runtime.NewRegistry(),
		LogSource:   logs.NewFileSource(core.SystemClock{}, 10*time.Millisecond),
		RotateCheck: 50 * time.Millisecond,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(p.Close)
	return p
}

// ref builds a unit reference running the fixture with extra settings.
func (e *env) ref(name string, fixtureEnv map[string]any, extra map[string]any) core.Ref {
	e.t.Helper()
	proc := map[string]any{
		"command": []any{"/bin/sh", fixturePath(e.t)},
		"cwd":     e.home,
		"env":     fixtureEnv,
		"restart": map[string]any{"delay": "100ms", "max_delay": "400ms"},
		"stop":    map[string]any{"timeout": "2s"},
	}
	for k, v := range extra {
		proc[k] = v
	}
	id := core.UnitID{Node: "local", Provider: Kind, Name: name}
	return core.Ref{ID: id, Spec: core.RawSpec{ID: id, Config: map[string]any{"process": proc}}}
}

// cleanupGroup kills whatever process group the unit has at the end of the
// test, by the pid this test started (never by name).
func cleanupGroup(t *testing.T, p *Provider, ref core.Ref) {
	t.Cleanup(func() {
		p.mu.Lock()
		u := p.units[ref.ID]
		p.mu.Unlock()
		if u == nil {
			return
		}
		o := u.observe()
		if o.PID > 1 {
			_ = procfs.SignalGroup(o.PID, syscall.SIGKILL)
		}
	})
}

func waitObs(t *testing.T, p *Provider, ref core.Ref, what string, cond func(core.Observation) bool) core.Observation {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var last core.Observation
	for time.Now().Before(deadline) {
		o, err := p.Observe(t.Context(), ref)
		if err != nil {
			t.Fatal(err)
		}
		if cond(o) {
			return o
		}
		last = o
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s; last observation %+v", what, last)
	return last
}

func groupGone(pgid int) bool {
	m, _ := procfs.GroupMembers(pgid)
	return len(m) == 0
}

type runnerRecord = runner.Record

func asValidation(err error, target **core.ValidationError) bool {
	return errors.As(err, target)
}
