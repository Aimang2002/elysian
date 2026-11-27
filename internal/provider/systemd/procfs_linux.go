//go:build linux

package systemd

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// readSelfCgroup returns /proc/self/cgroup.
func readSelfCgroup() (string, error) {
	b, err := os.ReadFile("/proc/self/cgroup")
	return string(b), err
}

// cgroupUsage is one reading of a unit's cgroup v2 files.
type cgroupUsage struct {
	cpuUsec   uint64
	memory    uint64
	processes int
}

// readCgroup reads cpu.stat (usage_usec), memory.current and cgroup.procs
// of the cgroup at root+cg. cg comes from systemd's ControlGroup property;
// it must be absolute and must not climb out of root.
func readCgroup(root, cg string) (cgroupUsage, error) {
	if !strings.HasPrefix(cg, "/") || strings.Contains(cg, "..") {
		return cgroupUsage{}, fmt.Errorf("unexpected control group %q", cg)
	}
	dir := filepath.Join(root, cg)
	var u cgroupUsage
	stat, err := os.ReadFile(filepath.Join(dir, "cpu.stat"))
	if err != nil {
		return u, err
	}
	sc := bufio.NewScanner(bytes.NewReader(stat))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "usage_usec "); ok {
			u.cpuUsec, _ = strconv.ParseUint(strings.TrimSpace(v), 10, 64)
		}
	}
	if mem, err := os.ReadFile(filepath.Join(dir, "memory.current")); err == nil {
		u.memory, _ = strconv.ParseUint(strings.TrimSpace(string(mem)), 10, 64)
	}
	if procs, err := os.ReadFile(filepath.Join(dir, "cgroup.procs")); err == nil {
		for _, l := range strings.Split(string(procs), "\n") {
			if strings.TrimSpace(l) != "" {
				u.processes++
			}
		}
	}
	return u, nil
}
