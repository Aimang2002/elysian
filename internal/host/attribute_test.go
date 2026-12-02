package host

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/registry"
)

// cgroupOwner is a provider that recognises processes by cgroup prefix,
// like the systemd and docker providers do.
type cgroupOwner struct {
	kind   string
	groups map[string]string // unit name -> cgroup
}

func (p *cgroupOwner) Kind() string                { return p.kind }
func (p *cgroupOwner) Validate(core.RawSpec) error { return nil }
func (p *cgroupOwner) Schema() core.JSONSchema     { return nil }
func (p *cgroupOwner) Observe(context.Context, core.Ref) (core.Observation, error) {
	return core.Observation{}, nil
}
func (p *cgroupOwner) Start(context.Context, core.Ref, core.StartOptions) error { return nil }
func (p *cgroupOwner) Stop(context.Context, core.Ref, core.StopOptions) error   { return nil }
func (p *cgroupOwner) OwnsProcess(_ context.Context, ref core.Ref, info core.ProcessInfo) bool {
	cg := p.groups[ref.ID.Name]
	return cg != "" && (info.Cgroup == cg || strings.HasPrefix(info.Cgroup, cg+"/"))
}

// plain is a provider without ProcessOwner (process units: main pid only).
type plain struct{ cgroupOwner }

func (p *plain) OwnsProcess() {}

func writeProc(t *testing.T, root string, pid, ppid int, cgroup string) {
	t.Helper()
	dir := filepath.Join(root, strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "stat"), strconv.Itoa(pid)+" (python3 (worker)) S "+strconv.Itoa(ppid)+" 1 1 0 -1 0\n")
	write(t, filepath.Join(dir, "cgroup"), "0::"+cgroup+"\n")
}

func TestAttribution(t *testing.T) {
	root := t.TempDir()
	// A process unit (main pid 100): its grandchild 102 uses the GPU.
	writeProc(t, root, 1, 0, "/init.scope")
	writeProc(t, root, 100, 1, "/user.slice/user-1000.slice/session-1.scope")
	writeProc(t, root, 101, 100, "/user.slice/user-1000.slice/session-1.scope")
	writeProc(t, root, 102, 101, "/user.slice/user-1000.slice/session-1.scope")
	// A forking systemd service: the GPU process is not a child of the
	// main pid but lives in the unit's control group.
	writeProc(t, root, 200, 1, "/system.slice/tts.service")
	writeProc(t, root, 201, 1, "/system.slice/tts.service/worker")
	// A container: a docker exec'd process (child of the shim, not of
	// the container's init) in the container's cgroup.
	writeProc(t, root, 300, 1, "/system.slice/containerd.service")
	writeProc(t, root, 301, 300, "/system.slice/docker-abc123abc123.scope")
	// Nobody's.
	writeProc(t, root, 400, 1, "/user.slice/user-1000.slice/session-2.scope")

	providers := core.NewRegistry[core.Provider]("provider")
	_ = providers.Register("process", &plain{cgroupOwner{kind: "process"}})
	_ = providers.Register("systemd", &cgroupOwner{kind: "systemd", groups: map[string]string{"tts": "/system.slice/tts.service"}})
	_ = providers.Register("docker", &cgroupOwner{kind: "docker", groups: map[string]string{"sovits": "/system.slice/docker-abc123abc123.scope"}})
	view := func(provider, name string, pid int, phase core.Phase) registry.View {
		v := registry.View{ID: core.UnitID{Node: "local", Provider: provider, Name: name}}
		v.Unit.Metadata.Name = name
		v.Unit.Spec.Provider = provider
		v.Status.Phase, v.Status.PID = phase, pid
		return v
	}
	units := []registry.View{
		view("process", "trainer", 100, core.PhaseRunning),
		view("systemd", "tts", 200, core.PhaseRunning),
		view("docker", "sovits", 300000, core.PhaseRunning),
		view("process", "stopped", 400, core.PhaseStopped), // not running: never matched
	}
	a := &Attributor{ProcRoot: root, Units: func() []registry.View { return units }, Providers: providers}
	got := a.Attribute(context.Background(), []int{102, 201, 301, 400, 999})
	want := map[int]string{102: "local/process/trainer", 201: "local/systemd/tts", 301: "local/docker/sovits"}
	if len(got) != len(want) {
		t.Fatalf("attribution %v, want %v", got, want)
	}
	for pid, u := range want {
		if got[pid] != u {
			t.Fatalf("pid %d -> %q, want %q (all: %v)", pid, got[pid], u, got)
		}
	}
	info, ok := a.Process(102)
	if !ok || len(info.Ancestors) != 3 || info.Ancestors[0] != 101 || info.Cgroup == "" {
		t.Fatalf("process info %+v", info)
	}
}
