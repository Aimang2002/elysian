// Package native implements the native Runner: fork/exec into a new
// session, output written straight to the log file, exit watched with
// wait(2) for own children and pidfd (falling back to /proc polling) for
// adopted processes.
package native

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/procfs"
	"github.com/Aimang2002/operations/internal/provider/process/runner"
)

// Name is the runner name used in specs.
const Name = "native"

// Runner is the native runner.
type Runner struct {
	clock core.Clock
	// pollInterval is used when pidfd is unavailable.
	pollInterval time.Duration
	// disablePidfd forces the /proc polling fallback (tests).
	disablePidfd bool
	bootID       func() (string, error)
}

// Option configures the runner.
type Option func(*Runner)

// WithPollInterval sets the /proc polling interval of the fallback.
func WithPollInterval(d time.Duration) Option { return func(r *Runner) { r.pollInterval = d } }

// WithoutPidfd forces the /proc polling fallback.
func WithoutPidfd() Option { return func(r *Runner) { r.disablePidfd = true } }

// WithBootID overrides the boot id source (tests).
func WithBootID(f func() (string, error)) Option { return func(r *Runner) { r.bootID = f } }

// New creates the native runner.
func New(clock core.Clock, opts ...Option) *Runner {
	r := &Runner{clock: clock, pollInterval: 500 * time.Millisecond, bootID: procfs.BootID}
	for _, o := range opts {
		o(r)
	}
	return r
}

// Name implements runner.Runner.
func (r *Runner) Name() string { return Name }

// Start implements runner.Runner.
func (r *Runner) Start(_ context.Context, req runner.StartRequest) (runner.Instance, error) {
	if len(req.Command) == 0 {
		return nil, fmt.Errorf("start %s: empty command", req.Unit)
	}
	bootID, err := r.bootID()
	if err != nil {
		return nil, err
	}
	logf, err := os.OpenFile(req.LogPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o640)
	if err != nil {
		return nil, fmt.Errorf("open log file: %w", err)
	}
	defer logf.Close()
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", os.DevNull, err)
	}
	defer devnull.Close()
	// Deliberately not exec.CommandContext: cancelling the caller's
	// context must never kill the service. Setsid puts the process in its
	// own session and process group, so it survives the manager and its
	// terminal; stdout/stderr are the log file itself, not a pipe.
	cmd := &exec.Cmd{
		Path:        req.Command[0],
		Args:        req.Command,
		Env:         req.Env,
		Dir:         req.Dir,
		Stdin:       devnull,
		Stdout:      logf,
		Stderr:      logf,
		SysProcAttr: &syscall.SysProcAttr{Setsid: true},
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", req.Unit, err)
	}
	pid := cmd.Process.Pid
	st, err := procfs.StartTime(pid)
	if err != nil {
		// The process exited immediately and was already reaped by nobody
		// yet: it still has a stat entry as a zombie, so this is rare.
		st = 0
	}
	inst := &child{
		base: base{
			rec: runner.Record{
				Runner: Name, PID: pid, PGID: pid, StartTime: st, BootID: bootID,
				StartedAt: r.clock.Now(), LogPath: req.LogPath, Command: append([]string(nil), req.Command...),
			},
			done:  make(chan struct{}),
			clock: r.clock,
		},
		cmd: cmd,
	}
	go inst.wait()
	return inst, nil
}

// Adopt implements runner.Runner.
func (r *Runner) Adopt(_ context.Context, rec runner.Record) (runner.Instance, error) {
	bootID, err := r.bootID()
	if err != nil {
		return nil, err
	}
	if rec.BootID != bootID || rec.PID <= 1 || rec.PGID <= 1 {
		return nil, runner.ErrGone
	}
	if !procfs.SameProcess(rec.PID, rec.StartTime) {
		return nil, runner.ErrGone
	}
	inst := &adopted{base: base{rec: rec, done: make(chan struct{}), clock: r.clock}, pidfd: -1, stop: make(chan struct{})}
	if !r.disablePidfd {
		fd, err := unix.PidfdOpen(rec.PID, 0)
		if err == nil {
			// The pid could have been reused between the check above and
			// pidfd_open; verify again now that the fd pins the process.
			if !procfs.SameProcess(rec.PID, rec.StartTime) {
				_ = unix.Close(fd)
				return nil, runner.ErrGone
			}
			inst.pidfd = fd
		}
	}
	go inst.watch(r.pollInterval)
	return inst, nil
}

type base struct {
	rec      runner.Record
	done     chan struct{}
	clock    core.Clock
	mu       sync.Mutex
	exit     core.ExitInfo
	exitDone bool
}

func (b *base) Record() runner.Record { return b.rec }
func (b *base) Done() <-chan struct{} { return b.done }
func (b *base) GroupAlive() bool {
	m, err := procfs.GroupMembers(b.rec.PGID)
	return err == nil && len(m) > 0
}

func (b *base) Exit() core.ExitInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.exit
}

func (b *base) finish(e core.ExitInfo) {
	b.mu.Lock()
	if b.exitDone {
		b.mu.Unlock()
		return
	}
	b.exit, b.exitDone = e, true
	b.mu.Unlock()
	close(b.done)
}

func (b *base) exited() bool {
	select {
	case <-b.done:
		return true
	default:
		return false
	}
}

// signalGroup signals the process group after checking that it still
// belongs to this instance: some member must be in the instance's session
// (the session id equals the original pgid because of setsid).
func (b *base) signalGroup(sig syscall.Signal) error {
	members, err := procfs.GroupMembers(b.rec.PGID)
	if err != nil {
		return err
	}
	ours := false
	for _, m := range members {
		if m.Session == b.rec.PGID {
			ours = true
		}
	}
	if !ours {
		return procfs.ErrNotFound
	}
	return procfs.SignalGroup(b.rec.PGID, sig)
}

// child is an instance started by this manager process.
type child struct {
	base
	cmd *exec.Cmd
}

func (c *child) Adopted() bool { return false }
func (c *child) Release()      {}

func (c *child) wait() {
	err := c.cmd.Wait()
	info := core.ExitInfo{Reason: core.ExitUnknown, At: c.clock.Now()}
	if ps := c.cmd.ProcessState; ps != nil {
		if ws, ok := ps.Sys().(syscall.WaitStatus); ok {
			switch {
			case ws.Exited():
				code := ws.ExitStatus()
				info.Reason, info.Code = core.ExitCode, &code
			case ws.Signaled():
				info.Reason, info.Signal = core.ExitSignaled, procfs.SignalName(ws.Signal())
			}
		}
	} else if err != nil {
		info.Reason = core.ExitUnknown
	}
	c.finish(info)
}

func (c *child) Signal(sig syscall.Signal, group bool) error {
	if group {
		return c.signalGroup(sig)
	}
	if c.exited() {
		return procfs.ErrNotFound
	}
	// os.Process.Signal uses a pidfd internally and cannot hit a reused pid
	// while the child is not yet reaped.
	if c.rec.PID <= 1 {
		return procfs.ErrUnsafeSignal
	}
	if err := c.cmd.Process.Signal(sig); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			return procfs.ErrNotFound
		}
		return fmt.Errorf("signal %d: %w", c.rec.PID, err)
	}
	return nil
}

// adopted is an instance re-adopted after a manager restart. It is not our
// child, so its exit status cannot be collected.
type adopted struct {
	base
	pidfd    int
	stop     chan struct{}
	stopOnce sync.Once
	fdMu     sync.Mutex
}

func (a *adopted) Adopted() bool { return true }

func (a *adopted) Release() { a.stopOnce.Do(func() { close(a.stop) }) }

func (a *adopted) watch(poll time.Duration) {
	defer a.closeFD()
	for {
		if a.pidfd >= 0 {
			fds := []unix.PollFd{{Fd: int32(a.pidfd), Events: unix.POLLIN}}
			n, err := unix.Poll(fds, int(poll/time.Millisecond))
			if err == nil && n > 0 {
				a.finish(core.ExitInfo{Reason: core.ExitUnknown, At: a.clock.Now()})
				return
			}
			if err != nil && !errors.Is(err, unix.EINTR) {
				// Fall back to polling /proc.
				a.closeFD()
			}
		} else {
			if !procfs.SameProcess(a.rec.PID, a.rec.StartTime) {
				a.finish(core.ExitInfo{Reason: core.ExitUnknown, At: a.clock.Now()})
				return
			}
			select {
			case <-a.stop:
				return
			case <-time.After(poll):
			}
			continue
		}
		select {
		case <-a.stop:
			return
		default:
		}
	}
}

func (a *adopted) closeFD() {
	a.fdMu.Lock()
	defer a.fdMu.Unlock()
	if a.pidfd >= 0 {
		_ = unix.Close(a.pidfd)
		a.pidfd = -1
	}
}

func (a *adopted) Signal(sig syscall.Signal, group bool) error {
	if group {
		return a.signalGroup(sig)
	}
	if a.exited() {
		return procfs.ErrNotFound
	}
	a.fdMu.Lock()
	fd := a.pidfd
	if fd >= 0 {
		err := unix.PidfdSendSignal(fd, sig, nil, 0)
		a.fdMu.Unlock()
		if errors.Is(err, unix.ESRCH) {
			return procfs.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("signal %d: %w", a.rec.PID, err)
		}
		return nil
	}
	a.fdMu.Unlock()
	if !procfs.SameProcess(a.rec.PID, a.rec.StartTime) {
		return procfs.ErrNotFound
	}
	return procfs.SignalProcess(a.rec.PID, sig)
}
