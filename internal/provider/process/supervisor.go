package process

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"syscall"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/logs"
	"github.com/Aimang2002/elysian/internal/procfs"
	"github.com/Aimang2002/elysian/internal/provider/process/runner"
)

// unit is the supervision state machine of one process unit.
//
//	stopped --start--> running --exit--> backoff --timer--> running
//	                      |                 \--> exited (clean, no restart)
//	                      |                  \-> failed (error, no restart)
//	                      \--stop--> stopping --> stopped
//
// All fields below mu are guarded by it. Process spawning happens under
// mu on purpose: it serializes start against exit handling and timers for
// this one unit. File writes happen outside mu (see writeRecord).
type unit struct {
	p  *Provider
	id core.UnitID

	recMu      sync.Mutex
	recWritten uint64

	mu          sync.Mutex
	spec        Spec
	phase       core.Phase
	inst        runner.Instance
	gen         uint64
	startedAt   time.Time
	restarts    int
	delay       time.Duration
	nextRestart time.Time
	timer       core.Timer
	exit        *core.ExitInfo
	completed   bool
	message     string
	// reason is the start_failed reason of the last failed start (nil
	// when the last start worked or the unit was stopped).
	reasonCode   string
	reasonParams map[string]string
	stopping     bool
	released     bool
	stopRotate   chan struct{}
	recSeq       uint64
	// runFP is the fingerprint of the spec the current instance was
	// started with (see Fingerprint).
	runFP     string
	lastCPU   float64
	lastCPUAt time.Time
}

func (u *unit) snapshotLocked() core.Observation {
	o := core.Observation{
		ID: u.id, Phase: u.phase, Restarts: u.restarts, NextRestartAt: u.nextRestart,
		Completed: u.completed, Message: u.message, ObservedAt: u.p.opts.Clock.Now(),
		RunsToCompletion: u.spec.Type == TypeOneshot,
		ReasonCode:       u.reasonCode, ReasonParams: u.reasonParams,
	}
	if u.exit != nil {
		e := *u.exit
		o.Exit = &e
	}
	if u.inst != nil {
		o.PID = u.inst.Record().PID
		o.StartedAt = u.startedAt
		o.Adopted = u.inst.Adopted()
		o.RunFingerprint = u.runFP
	}
	return o
}

func (u *unit) observe() core.Observation {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.snapshotLocked()
}

// recordLocked captures the record to persist; nil means "remove". Every
// call must be followed by commit, which performs the write.
func (u *unit) recordLocked() (uint64, *stateRecord) {
	u.p.writes.Add(1)
	u.recSeq++
	if u.phase == core.PhaseStopped || u.phase == core.PhaseUnknown {
		return u.recSeq, nil
	}
	r := &stateRecord{
		Unit: u.id.String(), State: u.phase, BootID: u.p.bootID, Restarts: u.restarts, Delay: u.delay,
		NextRestartAt: u.nextRestart, Exit: u.exit, Completed: u.completed, Message: u.message,
		ReasonCode: u.reasonCode, ReasonParams: u.reasonParams,
		UpdatedAt: u.p.opts.Clock.Now(),
	}
	if u.inst != nil {
		rec := u.inst.Record()
		r.Process = &rec
		r.Fingerprint = u.runFP
	}
	return u.recSeq, r
}

// commit persists the current state and notifies watchers. It must be
// called without mu held, with the values returned by recordLocked.
func (u *unit) commit(seq uint64, rec *stateRecord) {
	defer u.p.writes.Done()
	u.writeRecord(seq, rec)
	u.p.notify(u.id)
}

// start starts the unit unless it is already running.
func (u *unit) start(ctx context.Context, spec Spec) error {
	req, perr := u.p.prepare(u.id, spec)
	u.mu.Lock()
	u.spec = spec
	switch u.phase {
	case core.PhaseRunning, core.PhaseStarting:
		u.mu.Unlock()
		return nil
	case core.PhaseStopping:
		u.mu.Unlock()
		return core.Errorf(core.CodeConflict, "unit %s is stopping", u.id)
	}
	u.cancelTimerLocked()
	u.delay, u.restarts, u.nextRestart = 0, 0, time.Time{}
	err := perr
	if err == nil {
		err = u.spawnLocked(ctx, req)
	}
	if err != nil {
		u.phase, u.message, u.exit, u.completed = core.PhaseFailed, err.Error(), nil, false
		u.reasonCode, u.reasonParams = startReason(err)
		err = asStartError(err)
	}
	seq, rec := u.recordLocked()
	u.mu.Unlock()
	u.commit(seq, rec)
	return err
}

func (u *unit) spawnLocked(ctx context.Context, req runner.StartRequest) error {
	r, err := u.p.opts.Runners.Lookup(u.spec.Runner)
	if err != nil {
		return err
	}
	inst, err := r.Start(ctx, req)
	if err != nil {
		return err
	}
	u.attachLocked(inst)
	u.runFP = fingerprintOf(u.spec)
	return nil
}

// attachLocked makes inst the current instance and starts watching it.
func (u *unit) attachLocked(inst runner.Instance) {
	u.gen++
	gen := u.gen
	u.inst = inst
	u.phase = core.PhaseRunning
	u.startedAt = inst.Record().StartedAt
	u.exit, u.completed, u.message, u.nextRestart = nil, false, "", time.Time{}
	u.reasonCode, u.reasonParams = "", nil
	stop := make(chan struct{})
	u.stopRotate = stop
	go u.watch(inst, gen)
	logSpec := u.spec.Logs
	go core.RunLoop(core.WithLoops(context.Background(), u.p.opts.Loops), "process.rotate",
		func(context.Context) { u.rotateLoop(inst, logSpec, stop) })
}

func (u *unit) watch(inst runner.Instance, gen uint64) {
	<-inst.Done()
	u.mu.Lock()
	if gen != u.gen || u.released {
		u.mu.Unlock()
		return
	}
	u.stopRotateLocked()
	ex := inst.Exit()
	u.exit = &ex
	u.inst = nil
	if u.stopping {
		// stop() finalizes the state.
		u.mu.Unlock()
		u.p.notify(u.id)
		return
	}
	u.applyPolicyLocked()
	seq, rec := u.recordLocked()
	u.mu.Unlock()
	u.commit(seq, rec)
}

// applyPolicyLocked decides what happens after an unexpected exit.
func (u *unit) applyPolicyLocked() {
	now := u.p.opts.Clock.Now()
	rs := u.spec.Restart
	if !u.startedAt.IsZero() && now.Sub(u.startedAt) >= rs.StableAfter {
		u.delay = 0
	}
	success := u.exit.Success()
	restart := rs.Policy == RestartAlways || (rs.Policy == RestartOnFailure && !success)
	switch {
	case restart:
		u.scheduleRestartLocked(now)
	case success:
		u.phase = core.PhaseExited
		u.completed = u.spec.Type == TypeOneshot
	default:
		u.phase = core.PhaseFailed
	}
}

// scheduleRestartLocked enters backoff: the next attempt runs after the
// current delay, which then doubles up to max_delay.
func (u *unit) scheduleRestartLocked(now time.Time) {
	rs := u.spec.Restart
	d := u.delay
	if d <= 0 {
		d = rs.Delay
	}
	next := d * 2
	if next > rs.MaxDelay {
		next = rs.MaxDelay
	}
	u.delay = next
	u.phase = core.PhaseBackoff
	u.nextRestart = now.Add(d)
	gen := u.gen
	u.cancelTimerLocked()
	u.timer = u.p.opts.Clock.AfterFunc(d, func() { u.restartFromBackoff(gen) })
}

// BackoffDelays returns the first n backoff delays for a restart spec; it
// documents and tests the doubling-with-cap rule.
func BackoffDelays(rs RestartSpec, n int) []time.Duration {
	out := make([]time.Duration, 0, n)
	d := rs.Delay
	for i := 0; i < n; i++ {
		out = append(out, d)
		d *= 2
		if d > rs.MaxDelay {
			d = rs.MaxDelay
		}
	}
	return out
}

func (u *unit) restartFromBackoff(gen uint64) {
	u.mu.Lock()
	if u.released || u.phase != core.PhaseBackoff || u.gen != gen {
		u.mu.Unlock()
		return
	}
	spec := u.spec
	u.mu.Unlock()

	req, perr := u.p.prepare(u.id, spec)

	u.mu.Lock()
	if u.released || u.phase != core.PhaseBackoff || u.gen != gen {
		u.mu.Unlock()
		return
	}
	u.timer = nil
	u.restarts++
	err := perr
	if err == nil {
		err = u.spawnLocked(context.Background(), req)
	}
	if err != nil {
		u.message = "restart failed: " + err.Error()
		u.reasonCode, u.reasonParams = startReason(err)
		u.scheduleRestartLocked(u.p.opts.Clock.Now())
	}
	seq, rec := u.recordLocked()
	u.mu.Unlock()
	u.commit(seq, rec)
}

func (u *unit) cancelTimerLocked() {
	if u.timer != nil {
		u.timer.Stop()
		u.timer = nil
	}
}

func (u *unit) stopRotateLocked() {
	if u.stopRotate != nil {
		close(u.stopRotate)
		u.stopRotate = nil
	}
}

// stop stops the unit and waits until its process tree is gone.
func (u *unit) stop(ctx context.Context, spec *Spec, override time.Duration) error {
	u.mu.Lock()
	if spec != nil {
		u.spec = *spec
	}
	u.cancelTimerLocked()
	inst := u.inst
	if u.phase == core.PhaseStopping {
		u.mu.Unlock()
		return core.Errorf(core.CodeConflict, "unit %s is already stopping", u.id)
	}
	if inst == nil {
		u.phase, u.nextRestart, u.completed = core.PhaseStopped, time.Time{}, false
		u.reasonCode, u.reasonParams = "", nil
		seq, rec := u.recordLocked()
		u.mu.Unlock()
		u.commit(seq, rec)
		return nil
	}
	u.stopping = true
	u.phase = core.PhaseStopping
	cfg := u.spec.Stop
	u.mu.Unlock()
	u.p.notify(u.id)

	err := u.p.terminate(ctx, inst, cfg, override)

	u.mu.Lock()
	u.stopping = false
	u.phase = core.PhaseStopped
	u.nextRestart = time.Time{}
	u.completed = false
	u.reasonCode, u.reasonParams = "", nil
	if u.inst == inst {
		u.inst = nil
		u.gen++ // the watcher of inst must not act any more
		u.stopRotateLocked()
		if done(inst) {
			ex := inst.Exit()
			u.exit = &ex
		}
	}
	if err != nil {
		u.message = err.Error()
	} else {
		u.message = ""
	}
	seq, rec := u.recordLocked()
	u.mu.Unlock()
	u.commit(seq, rec)
	return err
}

func done(inst runner.Instance) bool {
	select {
	case <-inst.Done():
		return true
	default:
		return false
	}
}

// terminate sends the stop signal, waits for the grace period and then
// escalates to SIGKILL. With kill_tree it waits until no process of the
// group is left, so no orphans remain.
func (p *Provider) terminate(ctx context.Context, inst runner.Instance, cfg StopSpec, override time.Duration) error {
	timeout := cfg.Timeout
	if override > 0 {
		timeout = override
	}
	gone := func() bool { return done(inst) && (!cfg.KillTree || !inst.GroupAlive()) }
	if err := inst.Signal(cfg.Signal, cfg.KillTree); err != nil && !errors.Is(err, procfs.ErrNotFound) {
		return fmt.Errorf("send %s: %w", procfs.SignalName(cfg.Signal), err)
	}
	if p.waitUntil(ctx, timeout, gone) {
		return nil
	}
	p.log.Warn("stop timeout, sending KILL", "pid", inst.Record().PID, "timeout", timeout)
	if err := inst.Signal(syscall.SIGKILL, cfg.KillTree); err != nil && !errors.Is(err, procfs.ErrNotFound) {
		return fmt.Errorf("send KILL: %w", err)
	}
	if p.waitUntil(context.WithoutCancel(ctx), 10*time.Second, gone) {
		return nil
	}
	return fmt.Errorf("process group %d still alive after KILL", inst.Record().PGID)
}

func (p *Provider) waitUntil(ctx context.Context, d time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(d)
	for {
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return cond()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func (u *unit) rotateLoop(inst runner.Instance, ls LogSpec, stop <-chan struct{}) {
	t := u.p.opts.Clock.NewTicker(u.p.opts.RotateCheck)
	defer t.Stop()
	path := inst.Record().LogPath
	for {
		select {
		case <-stop:
			return
		case <-inst.Done():
			return
		case <-t.C():
			if _, err := logs.RotateIfLarger(path, ls.MaxSize, ls.Keep); err != nil {
				u.p.log.Warn("rotate log", "unit", u.id, "err", err)
			}
		}
	}
}

// adopt restores the unit from its run record after a manager restart.
func (u *unit) adopt(ctx context.Context, spec Spec) {
	rec, err := u.p.loadRecord(u.id.Name)
	u.mu.Lock()
	u.spec = spec
	u.phase = core.PhaseStopped
	if err != nil {
		u.p.log.Error("load run record", "unit", u.id, "err", err)
		u.message = err.Error()
	}
	if rec == nil || rec.BootID != u.p.bootID {
		// No record, or a record from a previous boot: nothing survived.
		seq, r := u.recordLocked()
		u.mu.Unlock()
		u.commit(seq, r)
		return
	}
	u.restarts, u.delay, u.completed, u.message = rec.Restarts, rec.Delay, rec.Completed, rec.Message
	u.reasonCode, u.reasonParams = rec.ReasonCode, rec.ReasonParams
	u.exit = rec.Exit
	now := u.p.opts.Clock.Now()
	switch rec.State {
	case core.PhaseRunning, core.PhaseStarting, core.PhaseStopping:
		if rec.Process == nil {
			break
		}
		r, lerr := u.p.opts.Runners.Lookup(rec.Process.Runner)
		var inst runner.Instance
		if lerr == nil {
			inst, err = r.Adopt(ctx, *rec.Process)
		} else {
			err = lerr
		}
		if err == nil {
			u.attachLocked(inst)
			u.startedAt = rec.Process.StartedAt
			// Records written before fingerprints existed leave it empty:
			// restart_required then stays unknown (false).
			u.runFP = rec.Fingerprint
			u.p.log.Info("re-adopted process", "unit", u.id, "pid", rec.Process.PID)
			break
		}
		if !errors.Is(err, runner.ErrGone) {
			u.p.log.Warn("re-adopt failed", "unit", u.id, "err", err)
		}
		// The process died while the manager was not running: its exit
		// status is unknown; the restart policy decides what happens.
		u.startedAt = rec.Process.StartedAt
		u.exit = &core.ExitInfo{Reason: core.ExitUnknown, At: now}
		u.message = "process exited while the manager was not running"
		u.applyPolicyLocked()
	case core.PhaseBackoff:
		d := rec.NextRestartAt.Sub(now)
		if d < 0 {
			d = 0
		}
		u.phase = core.PhaseBackoff
		u.nextRestart = now.Add(d)
		gen := u.gen
		u.timer = u.p.opts.Clock.AfterFunc(d, func() { u.restartFromBackoff(gen) })
	case core.PhaseExited, core.PhaseFailed:
		u.phase = rec.State
	}
	seq, r := u.recordLocked()
	u.mu.Unlock()
	u.commit(seq, r)
}

// setSpec updates the spec used for future starts (crash restarts
// included) without touching the running instance.
func (u *unit) setSpec(spec Spec) {
	u.mu.Lock()
	u.spec = spec
	u.mu.Unlock()
}

// release stops supervising without touching the process.
func (u *unit) release() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.released = true
	u.cancelTimerLocked()
	u.stopRotateLocked()
	if u.inst != nil {
		u.inst.Release()
	}
}

// stats samples CPU and memory of the unit's process group.
func (u *unit) stats() (core.Stats, error) {
	u.mu.Lock()
	inst := u.inst
	u.mu.Unlock()
	now := u.p.opts.Clock.Now()
	s := core.Stats{Time: now}
	if inst == nil {
		return s, nil
	}
	members, err := procfs.GroupMembers(inst.Record().PGID)
	if err != nil {
		return s, err
	}
	var ticks uint64
	var rss int64
	for _, m := range members {
		ticks += m.UTime + m.STime
		rss += m.RSSPages
	}
	s.Processes = len(members)
	s.CPUSeconds = float64(ticks) / procfs.ClockTicks
	s.RSSBytes = uint64(rss * procfs.PageSize())
	u.mu.Lock()
	if !u.lastCPUAt.IsZero() && now.After(u.lastCPUAt) && s.CPUSeconds >= u.lastCPU {
		s.CPUPercent = (s.CPUSeconds - u.lastCPU) / now.Sub(u.lastCPUAt).Seconds() * 100
	}
	u.lastCPU, u.lastCPUAt = s.CPUSeconds, now
	u.mu.Unlock()
	return s, nil
}
