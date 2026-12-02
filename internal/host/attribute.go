package host

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/registry"
)

// maxAncestors bounds the parent walk of a process.
const maxAncestors = 64

// Attributor tells which managed unit a process belongs to (SPEC-0008
// 3.2): the unit whose main process is the process or its nearest
// ancestor, otherwise a unit whose provider recognises it
// (core.ProcessOwner: a systemd unit's control group, a container's
// cgroup). Processes it cannot place are "other".
type Attributor struct {
	ProcRoot  string
	Units     func() []registry.View
	Providers *core.Registry[core.Provider]
}

// Process reads a process's parent chain and cgroup v2 path under
// ProcRoot.
func (a *Attributor) Process(pid int) (core.ProcessInfo, bool) {
	root := a.ProcRoot
	if root == "" {
		root = "/proc"
	}
	if _, ok := readPPID(root, pid); !ok {
		return core.ProcessInfo{}, false
	}
	info := core.ProcessInfo{PID: pid}
	cur := pid
	for i := 0; i < maxAncestors; i++ {
		pp, ok := readPPID(root, cur)
		if !ok || pp <= 0 {
			break
		}
		info.Ancestors = append(info.Ancestors, pp)
		if pp == 1 {
			break
		}
		cur = pp
	}
	if data, err := os.ReadFile(filepath.Join(root, strconv.Itoa(pid), "cgroup")); err == nil {
		for _, l := range strings.Split(string(data), "\n") {
			if p, ok := strings.CutPrefix(l, "0::"); ok {
				info.Cgroup = strings.TrimSpace(p)
			}
		}
	}
	return info, true
}

// readPPID parses the parent pid out of /proc/<pid>/stat (the field after
// the command, which may contain spaces and parentheses).
func readPPID(root string, pid int) (int, bool) {
	data, err := os.ReadFile(filepath.Join(root, strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, false
	}
	s := string(data)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 2 {
		return 0, false
	}
	pp, err := strconv.Atoi(f[1])
	return pp, err == nil
}

// Attribute maps each pid to the unit id it belongs to; unplaced pids are
// left out.
func (a *Attributor) Attribute(ctx context.Context, pids []int) map[int]string {
	out := map[int]string{}
	if a.Units == nil {
		return out
	}
	var running []registry.View
	mains := map[int]string{}
	for _, v := range a.Units() {
		if v.Status.Phase != core.PhaseRunning {
			continue
		}
		running = append(running, v)
		if v.Status.PID > 1 {
			mains[v.Status.PID] = v.ID.String()
		}
	}
	for _, pid := range pids {
		info, ok := a.Process(pid)
		if !ok {
			continue
		}
		chain := append([]int{pid}, info.Ancestors...)
		for _, p := range chain {
			if u, ok := mains[p]; ok {
				out[pid] = u
				break
			}
		}
		if _, done := out[pid]; done || a.Providers == nil {
			continue
		}
		for _, v := range running {
			p, ok := a.Providers.Get(v.Unit.Spec.Provider)
			if !ok {
				continue
			}
			owner, ok := p.(core.ProcessOwner)
			if !ok {
				continue
			}
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			owns := owner.OwnsProcess(cctx, v.Ref(), info)
			cancel()
			if owns {
				out[pid] = v.ID.String()
				break
			}
		}
	}
	return out
}
