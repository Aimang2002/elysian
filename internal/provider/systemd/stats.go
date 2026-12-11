package systemd

import (
	"context"
	"strings"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// cpuSample is the previous reading for the CPU percentage.
type cpuSample struct {
	usec uint64
	at   time.Time
}

// Stats implements core.Statser from cgroup v2: the unit's ControlGroup
// locates its directory under Options.CgroupRoot; CPU is usage_usec of
// cpu.stat (the percentage against the previous sample), memory is
// memory.current and processes count the lines of cgroup.procs.
func (p *Provider) Stats(ctx context.Context, ref core.Ref) (core.Stats, error) {
	u := p.remember(ref)
	b := p.busFor(u.Scope)
	path, err := b.unitPath(ctx, u.Unit)
	if err != nil {
		return core.Stats{}, p.controlErr(u, "read", err)
	}
	v, err := b.getProp(ctx, path, ifaceService, "ControlGroup")
	if err != nil {
		return core.Stats{}, p.controlErr(u, "read", err)
	}
	cg, _ := v.Value().(string)
	if cg == "" {
		return core.Stats{}, core.Errorf(core.CodeConflict, "unit %s is not running (no control group)", u.Unit)
	}
	use, err := readCgroup(p.opts.CgroupRoot, cg)
	if err != nil {
		return core.Stats{}, core.Errorf(core.CodeUnavailable, "cannot read the control group of %s: %v", u.Unit, err)
	}
	now := p.opts.Clock.Now()
	out := core.Stats{Time: now, CPUSeconds: float64(use.cpuUsec) / 1e6, RSSBytes: use.memory, Processes: use.processes}
	p.mu.Lock()
	prev, ok := p.prev[ref.ID]
	p.prev[ref.ID] = cpuSample{usec: use.cpuUsec, at: now}
	p.mu.Unlock()
	if ok && use.cpuUsec >= prev.usec {
		if wall := now.Sub(prev.at); wall > 0 {
			out.CPUPercent = float64(use.cpuUsec-prev.usec) / float64(wall.Microseconds()) * 100
		}
	}
	return out, nil
}

// OwnsProcess implements core.ProcessOwner: the process is in the unit's
// control group or below it (SPEC-0008, GPU memory by service).
func (p *Provider) OwnsProcess(ctx context.Context, ref core.Ref, proc core.ProcessInfo) bool {
	if proc.Cgroup == "" {
		return false
	}
	u := refOf(ref.Spec)
	b := p.busFor(u.Scope)
	path, err := b.unitPath(ctx, u.Unit)
	if err != nil {
		return false
	}
	v, err := b.getProp(ctx, path, ifaceService, "ControlGroup")
	if err != nil {
		return false
	}
	cg, _ := v.Value().(string)
	return cgroupContains(cg, proc.Cgroup)
}

// cgroupContains reports whether child is the cgroup parent or below it.
func cgroupContains(parent, child string) bool {
	if parent == "" || parent == "/" {
		return false
	}
	return child == parent || strings.HasPrefix(child, parent+"/")
}
