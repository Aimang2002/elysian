// Package diskguard watches the free space of the disk holding the
// panel's data directory (SPEC-0013 A5). Writers ask it before writing
// data that can be lost: below the low mark the host resource history is
// no longer written, below the critical mark the audit keeps only
// refusals and failures. The alerting rule data_disk_low reads it too.
package diskguard

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// The marks (SPEC-0013 A5).
const (
	// LowBytes and LowPercent: below either the level is low.
	LowBytes   = 1 << 30
	LowPercent = 5
	// CriticalBytes: below it the level is critical.
	CriticalBytes = 256 << 20
	// DefaultInterval is how often the disk is measured.
	DefaultInterval = time.Minute
)

// Statfs measures the file system holding path: the bytes available to
// the panel's user and the total size.
type Statfs func(path string) (available, total uint64, err error)

// Options configures a guard.
type Options struct {
	// Path is the data directory.
	Path string
	// Statfs measures it (default: the statfs system call).
	Statfs   Statfs
	Interval time.Duration
	Clock    core.Clock
	Logger   *slog.Logger
}

// Guard is a core.StorageGuard.
type Guard struct {
	o Options

	mu     sync.Mutex
	status core.StorageStatus
	failed bool // the last measurement failed (logged once)
}

var _ core.StorageGuard = (*Guard)(nil)

// New creates a guard and measures once.
func New(o Options) *Guard {
	if o.Statfs == nil {
		o.Statfs = statfs
	}
	if o.Interval <= 0 {
		o.Interval = DefaultInterval
	}
	if o.Clock == nil {
		o.Clock = core.SystemClock{}
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	g := &Guard{o: o, status: core.StorageStatus{Path: o.Path}}
	g.Check()
	return g
}

// Level returns the level for available out of total bytes.
func Level(available, total uint64) core.StorageLevel {
	switch {
	case available < CriticalBytes:
		return core.StorageCritical
	case available < LowBytes || (total > 0 && available*100 < LowPercent*total):
		return core.StorageLow
	}
	return core.StorageOK
}

// StorageStatus implements core.StorageGuard.
func (g *Guard) StorageStatus() core.StorageStatus {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.status
}

// Check measures the disk now and logs a change of level. A failed
// measurement keeps the last level.
func (g *Guard) Check() core.StorageStatus {
	avail, total, err := g.o.Statfs(g.o.Path)
	now := g.o.Clock.Now()
	g.mu.Lock()
	prev := g.status
	if err != nil {
		first := !g.failed
		g.failed = true
		st := g.status
		g.mu.Unlock()
		if first {
			g.o.Logger.Warn("cannot measure the data directory's disk", "path", g.o.Path, "err", err)
		}
		return st
	}
	g.failed = false
	g.status = core.StorageStatus{Path: g.o.Path, Level: Level(avail, total), AvailableBytes: avail, TotalBytes: total,
		CheckedAt: now, Known: true}
	st := g.status
	g.mu.Unlock()
	if st.Level != prev.Level || !prev.Known {
		args := []any{"path", st.Path, "level", st.Level.String(), "available_mib", avail >> 20, "total_mib", total >> 20}
		switch st.Level {
		case core.StorageCritical:
			g.o.Logger.Error("data disk almost full: resource history and successful dry runs in the audit are no longer written", args...)
		case core.StorageLow:
			g.o.Logger.Warn("data disk low: resource history is no longer written", args...)
		default:
			if prev.Known {
				g.o.Logger.Info("data disk has room again: everything is written", args...)
			}
		}
	}
	return st
}

// Run measures every Interval until ctx is done.
func (g *Guard) Run(ctx context.Context) {
	t := g.o.Clock.NewTicker(g.o.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
			g.Check()
		}
	}
}

// FixtureStatfs reads sizes from a fixture file (host.statfs_file) instead
// of the file systems: lines "<mount> <total> <used> <available>"; the
// longest mount point that contains path wins.
func FixtureStatfs(file string) Statfs {
	return func(path string) (uint64, uint64, error) {
		data, err := os.ReadFile(file)
		if err != nil {
			return 0, 0, err
		}
		best := -1
		var avail, total uint64
		for _, line := range strings.Split(string(data), "\n") {
			f := strings.Fields(line)
			if len(f) != 4 || strings.HasPrefix(f[0], "#") || !within(path, f[0]) || len(f[0]) <= best {
				continue
			}
			t, err1 := strconv.ParseUint(f[1], 10, 64)
			a, err2 := strconv.ParseUint(f[3], 10, 64)
			if err1 != nil || err2 != nil {
				continue
			}
			best, avail, total = len(f[0]), a, t
		}
		if best < 0 {
			return 0, 0, os.ErrNotExist
		}
		return avail, total, nil
	}
}

func within(path, mount string) bool {
	mount = filepath.Clean(mount)
	path = filepath.Clean(path)
	return mount == "/" || path == mount || strings.HasPrefix(path, mount+"/")
}
