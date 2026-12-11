// Package process implements the process Provider: it supervises
// arbitrary commands (binaries, scripts, Python in a venv, Node, ...) with
// restart policies and exponential backoff, re-adopts them after a manager
// restart and serves their logs and resource usage.
package process

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/procfs"
	"github.com/Aimang2002/elysian/internal/provider/process/runner"
	"github.com/Aimang2002/elysian/internal/provider/process/runtime"
)

// Kind is the provider name.
const Kind = "process"

// Options configures the provider.
type Options struct {
	// RunDir holds run/<name>.json records (required).
	RunDir string
	// LogsDir holds <name>.log files (required).
	LogsDir string
	// HomeDir is the default working directory (default: the user's home).
	HomeDir  string
	Clock    core.Clock
	Logger   *slog.Logger
	Runners  *runner.Registry
	Runtimes *runtime.Registry
	// LogSource serves the log files (the "file" source).
	LogSource core.LogSource
	// RotateCheck is how often log sizes are checked (default 10s).
	RotateCheck time.Duration
	// BootID returns the kernel boot id (default procfs.BootID).
	BootID func() (string, error)
	// Loops supervises the log rotation loops (SPEC-0013 A6; default:
	// logs to Logger).
	Loops *core.Loops
}

// Provider is the process provider.
type Provider struct {
	opts   Options
	log    *slog.Logger
	bootID string

	// writes tracks run-record writes in flight so Close can wait for them.
	writes sync.WaitGroup

	mu    sync.Mutex
	units map[core.UnitID]*unit
	dirty map[core.UnitID]struct{}
	wake  chan struct{}
}

var (
	_ core.Provider            = (*Provider)(nil)
	_ core.Watcher             = (*Provider)(nil)
	_ core.Adopter             = (*Provider)(nil)
	_ core.Forgetter           = (*Provider)(nil)
	_ core.Logger              = (*Provider)(nil)
	_ core.Statser             = (*Provider)(nil)
	_ core.Defaulter           = (*Provider)(nil)
	_ core.Templater           = (*Provider)(nil)
	_ core.Preflighter         = (*Provider)(nil)
	_ core.ConfigFingerprinter = (*Provider)(nil)
)

// New creates the provider.
func New(opts Options) (*Provider, error) {
	if opts.RunDir == "" || opts.LogsDir == "" {
		return nil, fmt.Errorf("process provider: RunDir and LogsDir are required")
	}
	if opts.Clock == nil {
		opts.Clock = core.SystemClock{}
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.RotateCheck <= 0 {
		opts.RotateCheck = 10 * time.Second
	}
	if opts.Loops == nil {
		opts.Loops = &core.Loops{Logger: opts.Logger}
	}
	if opts.BootID == nil {
		opts.BootID = procfs.BootID
	}
	if opts.Runners == nil || opts.Runtimes == nil || opts.LogSource == nil {
		return nil, fmt.Errorf("process provider: Runners, Runtimes and LogSource are required")
	}
	if opts.HomeDir == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("process provider: %w", err)
		}
		opts.HomeDir = h
	}
	for _, d := range []string{opts.RunDir, opts.LogsDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, fmt.Errorf("process provider: %w", err)
		}
	}
	boot, err := opts.BootID()
	if err != nil {
		return nil, fmt.Errorf("process provider: %w", err)
	}
	return &Provider{
		opts: opts, log: opts.Logger.With("provider", Kind), bootID: boot,
		units: map[core.UnitID]*unit{}, dirty: map[core.UnitID]struct{}{}, wake: make(chan struct{}, 1),
	}, nil
}

// ValidatorOnly returns a provider that can only Validate and describe its
// Schema (no directories, no supervision). Offline tools such as
// import-legacy use it to check generated specs.
func ValidatorOnly(runners *runner.Registry, runtimes *runtime.Registry) *Provider {
	return &Provider{opts: Options{Runners: runners, Runtimes: runtimes}}
}

// Kind implements core.Provider.
func (p *Provider) Kind() string { return Kind }

// Display implements core.Displayer.
func (p *Provider) Display() core.Display {
	return core.Display{Code: "PROC", Title: "程序与脚本", Icon: "terminal", Order: 20}
}

// Defaults implements core.Defaulter: process units are repaired
// automatically by default.
func (p *Provider) Defaults() core.ProviderDefaults { return core.ProviderDefaults{AutoRepair: true} }

// Validate implements core.Provider.
func (p *Provider) Validate(raw core.RawSpec) error {
	s, v := decodeSpec(raw)
	if _, err := p.opts.Runners.Lookup(s.Runner); err != nil && !hasField(v, "process.runner") {
		v.AddC("process.runner", core.FieldUnknownRef, core.P("kind", "runner", "value", s.Runner, "known", strings.Join(p.opts.Runners.Names(), ", ")), "unknown runner %q (known: %v)", s.Runner, p.opts.Runners.Names())
	}
	if s.Runtime != nil {
		if t, ok := s.Runtime["type"].(string); ok && t != "" {
			rt, err := p.opts.Runtimes.Lookup(t)
			if err != nil {
				v.AddC("process.runtime.type", core.FieldUnknownRef, core.P("kind", "runtime", "value", t, "known", strings.Join(p.opts.Runtimes.Names(), ", ")), "unknown runtime %q (known: %v)", t, p.opts.Runtimes.Names())
			} else {
				v.Merge("process.runtime", rt.Validate(s.Runtime))
			}
		}
	}
	return v.Err()
}

func (p *Provider) decode(ref core.Ref) (Spec, error) {
	if err := p.Validate(ref.Spec); err != nil {
		return Spec{}, err
	}
	s, _ := decodeSpec(ref.Spec)
	return s, nil
}

// ensure returns the supervision state of a unit, adopting it from its run
// record the first time it is seen.
func (p *Provider) ensure(ctx context.Context, ref core.Ref) (*unit, Spec, error) {
	spec, err := p.decode(ref)
	if err != nil {
		return nil, Spec{}, err
	}
	p.mu.Lock()
	u, ok := p.units[ref.ID]
	if !ok {
		u = &unit{p: p, id: ref.ID, phase: core.PhaseUnknown}
		p.units[ref.ID] = u
	}
	p.mu.Unlock()
	if !ok {
		u.adopt(ctx, spec)
	} else {
		u.setSpec(spec)
	}
	return u, spec, nil
}

// Adopt implements core.Adopter.
func (p *Provider) Adopt(ctx context.Context, ref core.Ref) (core.Observation, error) {
	u, _, err := p.ensure(ctx, ref)
	if err != nil {
		return core.Observation{}, err
	}
	return u.observe(), nil
}

// Observe implements core.Provider.
func (p *Provider) Observe(ctx context.Context, ref core.Ref) (core.Observation, error) {
	return p.Adopt(ctx, ref)
}

// Start implements core.Provider.
func (p *Provider) Start(ctx context.Context, ref core.Ref, _ core.StartOptions) error {
	u, spec, err := p.ensure(ctx, ref)
	if err != nil {
		return err
	}
	return u.start(ctx, spec)
}

// Stop implements core.Provider.
func (p *Provider) Stop(ctx context.Context, ref core.Ref, opt core.StopOptions) error {
	u, spec, err := p.ensure(ctx, ref)
	if err != nil {
		return err
	}
	return u.stop(ctx, &spec, opt.Timeout)
}

// Forget implements core.Forgetter.
func (p *Provider) Forget(_ context.Context, id core.UnitID) {
	p.mu.Lock()
	u, ok := p.units[id]
	delete(p.units, id)
	p.mu.Unlock()
	if ok {
		u.release()
	}
}

// Close releases all supervision state without stopping any process (the
// manager is shutting down; ADR-0006).
func (p *Provider) Close() {
	p.mu.Lock()
	units := make([]*unit, 0, len(p.units))
	for _, u := range p.units {
		units = append(units, u)
	}
	p.mu.Unlock()
	for _, u := range units {
		u.release()
	}
	p.writes.Wait()
}

func (p *Provider) notify(id core.UnitID) {
	p.mu.Lock()
	p.dirty[id] = struct{}{}
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Watch implements core.Watcher. Changes are coalesced per unit: the
// latest observation of every changed unit is delivered.
func (p *Provider) Watch(ctx context.Context, sink chan<- core.Observation) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-p.wake:
		}
		p.mu.Lock()
		var batch []*unit
		for id := range p.dirty {
			if u, ok := p.units[id]; ok {
				batch = append(batch, u)
			}
		}
		p.dirty = map[core.UnitID]struct{}{}
		p.mu.Unlock()
		for _, u := range batch {
			select {
			case sink <- u.observe():
			case <-ctx.Done():
				return nil
			}
		}
	}
}

func (p *Provider) logPath(name string) string {
	return filepath.Join(p.opts.LogsDir, name+".log")
}

// Logs implements core.Logger.
func (p *Provider) Logs(ctx context.Context, ref core.Ref, q core.LogQuery) (core.LogStream, error) {
	return p.opts.LogSource.Open(ctx, p.logPath(ref.ID.Name), q)
}

// Stats implements core.Statser.
func (p *Provider) Stats(ctx context.Context, ref core.Ref) (core.Stats, error) {
	u, _, err := p.ensure(ctx, ref)
	if err != nil {
		return core.Stats{}, err
	}
	return u.stats()
}

// prepare resolves the spec into a runnable command.
func (p *Provider) prepare(id core.UnitID, s Spec) (runner.StartRequest, error) {
	dir := s.Cwd
	if dir == "" {
		dir = p.opts.HomeDir
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		cause := core.StartCauseWorkdirMissing
		if errors.Is(err, fs.ErrPermission) {
			cause = core.StartCausePermissionDenied
		}
		return runner.StartRequest{}, &startError{cause: cause, path: dir, err: fmt.Errorf("working directory %s does not exist", dir)}
	}
	env := baseEnv()
	if s.EnvFile != "" {
		path := s.EnvFile
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		fileEnv, err := parseEnvFile(path)
		if err != nil {
			return runner.StartRequest{}, err
		}
		for k, v := range fileEnv {
			env[k] = v
		}
	}
	for k, v := range s.Env {
		env[k] = v
	}
	rc := &runtime.Context{Dir: dir, Command: append([]string(nil), s.Command...), Env: env}
	if s.Runtime != nil {
		t, _ := s.Runtime["type"].(string)
		rt, err := p.opts.Runtimes.Lookup(t)
		if err != nil {
			return runner.StartRequest{}, err
		}
		if err := rt.Apply(s.Runtime, rc); err != nil {
			return runner.StartRequest{}, err
		}
	}
	exe, err := resolveExecutable(rc.Command[0], dir, rc.Env["PATH"])
	if err != nil {
		return runner.StartRequest{}, err
	}
	rc.Command[0] = exe
	return runner.StartRequest{Unit: id, Command: rc.Command, Env: envList(rc.Env), Dir: dir, LogPath: p.logPath(id.Name)}, nil
}
