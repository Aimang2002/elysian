package procfs

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// ClockTicks is USER_HZ, the unit of the time fields in /proc/<pid>/stat.
// It is 100 on every Linux architecture this project targets.
const ClockTicks = 100

// ErrUnsafeSignal is returned when a signal target fails the safety guard.
var ErrUnsafeSignal = errors.New("refusing to signal: target is pid/pgid <= 1 or the manager itself")

// ErrNotFound is returned when the process does not exist.
var ErrNotFound = errors.New("process not found")

// Stat is the subset of /proc/<pid>/stat this project uses.
type Stat struct {
	PID     int
	Comm    string
	State   byte
	PPID    int
	PGRP    int
	Session int
	// UTime and STime are in clock ticks.
	UTime uint64
	STime uint64
	// StartTime is the process start time in clock ticks since boot; with
	// the pid it identifies a process instance (pids are reused).
	StartTime uint64
	// RSSPages is the resident set size in pages.
	RSSPages int64
}

// Zombie reports whether the process has exited but not been reaped.
func (s Stat) Zombie() bool { return s.State == 'Z' || s.State == 'X' }

// ReadStat parses /proc/<pid>/stat.
func ReadStat(pid int) (Stat, error) {
	if pid <= 0 {
		return Stat{}, ErrNotFound
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			return Stat{}, ErrNotFound
		}
		return Stat{}, fmt.Errorf("read stat of %d: %w", pid, err)
	}
	return parseStat(data)
}

func parseStat(data []byte) (Stat, error) {
	// comm is in parentheses and may contain spaces and ')'.
	open := bytes.IndexByte(data, '(')
	closeIdx := bytes.LastIndexByte(data, ')')
	if open < 0 || closeIdx < open {
		return Stat{}, fmt.Errorf("malformed stat line")
	}
	var s Stat
	pid, err := strconv.Atoi(strings.TrimSpace(string(data[:open])))
	if err != nil {
		return Stat{}, fmt.Errorf("malformed stat pid: %w", err)
	}
	s.PID = pid
	s.Comm = string(data[open+1 : closeIdx])
	f := strings.Fields(string(data[closeIdx+1:]))
	// f[0] is field 3 (state); field n is f[n-3].
	if len(f) < 22 {
		return Stat{}, fmt.Errorf("malformed stat: %d fields", len(f))
	}
	s.State = f[0][0]
	ints := []struct {
		idx int
		dst *int
	}{{4, &s.PPID}, {5, &s.PGRP}, {6, &s.Session}}
	for _, x := range ints {
		v, err := strconv.Atoi(f[x.idx-3])
		if err != nil {
			return Stat{}, fmt.Errorf("malformed stat field %d: %w", x.idx, err)
		}
		*x.dst = v
	}
	u64 := []struct {
		idx int
		dst *uint64
	}{{14, &s.UTime}, {15, &s.STime}, {22, &s.StartTime}}
	for _, x := range u64 {
		v, err := strconv.ParseUint(f[x.idx-3], 10, 64)
		if err != nil {
			return Stat{}, fmt.Errorf("malformed stat field %d: %w", x.idx, err)
		}
		*x.dst = v
	}
	rss, err := strconv.ParseInt(f[24-3], 10, 64)
	if err != nil {
		return Stat{}, fmt.Errorf("malformed stat field 24: %w", err)
	}
	s.RSSPages = rss
	return s, nil
}

// StartTime returns the start time of pid in clock ticks since boot.
func StartTime(pid int) (uint64, error) {
	s, err := ReadStat(pid)
	if err != nil {
		return 0, err
	}
	return s.StartTime, nil
}

// SameProcess reports whether pid is alive (not a zombie) and still the
// instance that started at startTime.
func SameProcess(pid int, startTime uint64) bool {
	s, err := ReadStat(pid)
	return err == nil && !s.Zombie() && s.StartTime == startTime
}

// ListPIDs returns the pids of all processes.
func ListPIDs() ([]int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, fmt.Errorf("list /proc: %w", err)
	}
	pids := make([]int, 0, len(entries))
	for _, e := range entries {
		if pid, err := strconv.Atoi(e.Name()); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

// GroupMembers returns the live (non-zombie) processes of process group
// pgid. It returns nil for pgid <= 1.
func GroupMembers(pgid int) ([]Stat, error) {
	if pgid <= 1 {
		return nil, nil
	}
	pids, err := ListPIDs()
	if err != nil {
		return nil, err
	}
	var out []Stat
	for _, pid := range pids {
		s, err := ReadStat(pid)
		if err != nil {
			continue
		}
		if s.PGRP == pgid && !s.Zombie() {
			out = append(out, s)
		}
	}
	return out, nil
}

// BootID returns the kernel boot id; it changes on every boot.
func BootID() (string, error) {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", fmt.Errorf("read boot id: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

// BootTime returns the boot time as seconds since the epoch (btime).
func BootTime() (int64, error) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, fmt.Errorf("read /proc/stat: %w", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "btime ") {
			v, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "btime ")), 10, 64)
			if err != nil {
				return 0, fmt.Errorf("parse btime: %w", err)
			}
			return v, nil
		}
	}
	return 0, fmt.Errorf("btime not found in /proc/stat")
}

// PageSize is the memory page size in bytes.
func PageSize() int64 { return int64(os.Getpagesize()) }

// checkPID is the guard for single-process signals.
func checkPID(pid int) error {
	if pid <= 1 || pid == os.Getpid() {
		return fmt.Errorf("%w (pid %d)", ErrUnsafeSignal, pid)
	}
	return nil
}

// checkGroup is the guard for process-group signals.
func checkGroup(pgid int) error {
	if pgid <= 1 || pgid == unix.Getpgrp() || pgid == os.Getpid() {
		return fmt.Errorf("%w (pgid %d)", ErrUnsafeSignal, pgid)
	}
	return nil
}

// SignalProcess sends sig to one process after the safety guard.
func SignalProcess(pid int, sig syscall.Signal) error {
	if err := checkPID(pid); err != nil {
		return err
	}
	if err := unix.Kill(pid, sig); err != nil {
		if errors.Is(err, unix.ESRCH) {
			return ErrNotFound
		}
		return fmt.Errorf("signal %d: %w", pid, err)
	}
	return nil
}

// SignalGroup sends sig to every process of group pgid after the safety
// guard. It never calls kill with a pid argument >= -1.
func SignalGroup(pgid int, sig syscall.Signal) error {
	if err := checkGroup(pgid); err != nil {
		return err
	}
	if err := unix.Kill(-pgid, sig); err != nil {
		if errors.Is(err, unix.ESRCH) {
			return ErrNotFound
		}
		return fmt.Errorf("signal group %d: %w", pgid, err)
	}
	return nil
}

// ParseSignal maps a signal name ("TERM", "SIGTERM") to its number.
func ParseSignal(name string) (syscall.Signal, error) {
	n := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(name)), "SIG")
	switch n {
	case "TERM":
		return syscall.SIGTERM, nil
	case "INT":
		return syscall.SIGINT, nil
	case "QUIT":
		return syscall.SIGQUIT, nil
	case "HUP":
		return syscall.SIGHUP, nil
	case "KILL":
		return syscall.SIGKILL, nil
	case "USR1":
		return syscall.SIGUSR1, nil
	case "USR2":
		return syscall.SIGUSR2, nil
	}
	return 0, fmt.Errorf("unsupported signal %q (use TERM, INT, QUIT, HUP, KILL, USR1 or USR2)", name)
}

// SignalName returns the short name of a signal ("TERM").
func SignalName(sig syscall.Signal) string {
	return strings.TrimPrefix(unix.SignalName(sig), "SIG")
}
