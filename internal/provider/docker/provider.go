// Package docker is the docker Provider: it observes and controls existing
// containers through the Docker Engine API on a unix socket (ADR-0011).
// It never creates, removes or execs into containers, pulls images or
// touches networks and volumes; the client has no code for that.
package docker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// Kind is the provider kind.
const Kind = "docker"

// Options configures the provider.
type Options struct {
	// Socket is the daemon's unix socket (default /var/run/docker.sock).
	Socket string
	// Timeout bounds each API call (default 10s).
	Timeout time.Duration
	Clock   core.Clock
	Logger  *slog.Logger
}

// Provider is the docker provider.
type Provider struct {
	opts Options
	c    *client
	log  *slog.Logger

	mu    sync.Mutex
	units map[core.UnitID]string // unit -> container name
	prev  map[core.UnitID]statsSample
	// changed is signalled when the first unit appears (kept for tests;
	// the watcher no longer waits for it).
	changed chan struct{}
	// discover is signalled when the set of containers may have changed.
	discover chan struct{}

	// hooks for tests (named points in Watch).
	hook func(point string)
}

var (
	_ core.Provider          = (*Provider)(nil)
	_ core.Watcher           = (*Provider)(nil)
	_ core.Adopter           = (*Provider)(nil)
	_ core.Forgetter         = (*Provider)(nil)
	_ core.Logger            = (*Provider)(nil)
	_ core.Statser           = (*Provider)(nil)
	_ core.Restarter         = (*Provider)(nil)
	_ core.BootToggler       = (*Provider)(nil)
	_ core.Defaulter         = (*Provider)(nil)
	_ core.DeletePolicy      = (*Provider)(nil)
	_ core.Preflighter       = (*Provider)(nil)
	_ core.CapabilityLimiter = (*Provider)(nil)
	_ core.Discoverer        = (*Provider)(nil)
	_ core.DiscoveryNotifier = (*Provider)(nil)
)

// New creates the provider. Its watcher connects as soon as it runs,
// whether or not there are docker units (discovery needs the events).
func New(opts Options) *Provider {
	if opts.Socket == "" {
		opts.Socket = DefaultSocket
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 10 * time.Second
	}
	if opts.Clock == nil {
		opts.Clock = core.SystemClock{}
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	return &Provider{opts: opts, c: newClient(opts.Socket, opts.Timeout), log: opts.Logger.With("provider", Kind),
		units: map[core.UnitID]string{}, prev: map[core.UnitID]statsSample{}, changed: make(chan struct{}, 1),
		discover: make(chan struct{}, 1)}
}

// Kind implements core.Provider.
func (p *Provider) Kind() string { return Kind }

// Display implements core.Displayer.
func (p *Provider) Display() core.Display {
	return core.Display{Code: "DOCKER", Title: "Docker 容器", Icon: "docker", Order: 10}
}

// Defaults implements core.Defaulter: Docker has its own restart policies,
// so the reconciler does not repair docker units by default (overview 7.1).
func (p *Provider) Defaults() core.ProviderDefaults { return core.ProviderDefaults{AutoRepair: false} }

// StopsBeforeDelete implements core.DeletePolicy: deleting a docker unit
// only removes the panel's configuration ("取消纳管"); the container is
// neither stopped nor removed.
func (p *Provider) StopsBeforeDelete() bool { return false }

// DeniedCapabilities implements core.CapabilityLimiter. Docker units have
// no exec; state-dependent limits come with each observation.
func (p *Provider) DeniedCapabilities(core.Ref) []core.Capability {
	return []core.Capability{core.CapExec}
}

// containerNameRe is Docker's rule for container names.
var containerNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

// container returns spec.docker.container.
func containerOf(raw core.RawSpec) string {
	d, _ := raw.Config["docker"].(map[string]any)
	s, _ := d["container"].(string)
	return s
}

// Validate implements core.Provider. It checks the format only and never
// contacts Docker (provider contract).
func (p *Provider) Validate(raw core.RawSpec) error {
	v := &core.ValidationError{}
	known := append(core.GenericSpecKeys(), "docker")
	for k := range raw.Config {
		if k != "docker" {
			v.AddUnknown(k, k, known)
		}
	}
	d, ok := raw.Config["docker"]
	if !ok {
		v.AddC("docker", core.FieldRequired, nil, "required: the docker section names the container")
		return v.Err()
	}
	m, ok := d.(map[string]any)
	if !ok {
		v.AddC("docker", core.FieldType, core.P("expected", "mapping"), "must be a mapping")
		return v.Err()
	}
	for k := range m {
		if k != "container" {
			v.AddUnknown("docker."+k, k, []string{"container"})
		}
	}
	name, isStr := m["container"].(string)
	switch {
	case m["container"] == nil:
		v.AddC("docker.container", core.FieldRequired, core.P("example", "napcat"), "required: the container name")
	case !isStr:
		v.AddC("docker.container", core.FieldType, core.P("expected", "string"), "must be a string")
	case !containerNameRe.MatchString(strings.TrimPrefix(name, "/")):
		v.AddC("docker.container", core.FieldInvalidName, core.P("value", name), "not a valid container name")
	}
	return v.Err()
}

func (p *Provider) remember(ref core.Ref) string {
	name := strings.TrimPrefix(containerOf(ref.Spec), "/")
	p.mu.Lock()
	_, had := p.units[ref.ID]
	p.units[ref.ID] = name
	first := len(p.units) == 1 && !had
	p.mu.Unlock()
	if first {
		select {
		case p.changed <- struct{}{}:
		default:
		}
	}
	return name
}

// Forget implements core.Forgetter.
func (p *Provider) Forget(_ context.Context, id core.UnitID) {
	p.mu.Lock()
	delete(p.units, id)
	delete(p.prev, id)
	p.mu.Unlock()
}

// Adopt implements core.Adopter: containers outlive the manager, adopting
// is observing.
func (p *Provider) Adopt(ctx context.Context, ref core.Ref) (core.Observation, error) {
	return p.Observe(ctx, ref)
}

// Observe implements core.Provider. A daemon that cannot be reached or a
// missing container is an observation (unknown with a reason code), not
// an error: only docker units are affected.
func (p *Provider) Observe(ctx context.Context, ref core.Ref) (core.Observation, error) {
	name := p.remember(ref)
	return p.observe(ctx, ref.ID, name), nil
}

func (p *Provider) observe(ctx context.Context, id core.UnitID, name string) core.Observation {
	now := p.opts.Clock.Now()
	if _, err := p.c.version(ctx); err != nil {
		return unavailable(id, now, err)
	}
	in, err := p.c.inspect(ctx, name)
	switch {
	case errors.Is(err, errNotFound):
		return core.Observation{ID: id, Phase: core.PhaseUnknown, ObservedAt: now, Message: "container " + name + " does not exist",
			ReasonCode: core.ReasonContainerMissing, ReasonParams: map[string]string{"container": name},
			Unavailable: []core.Capability{core.CapStart, core.CapStop, core.CapRestart, core.CapLogs, core.CapStats, core.CapSetBoot}}
	case err != nil:
		return unavailable(id, now, err)
	}
	return mapState(id, in, now)
}

func unavailable(id core.UnitID, now time.Time, err error) core.Observation {
	detail := err.Error()
	var ue *unavailableError
	if errors.As(err, &ue) {
		detail = ue.detail
	}
	return core.Observation{ID: id, Phase: core.PhaseUnknown, ObservedAt: now, Message: "docker unavailable: " + detail,
		ProviderUnavailable: true,
		ReasonCode:          core.ReasonDockerUnavailable, ReasonParams: map[string]string{"cause": classify(err), "detail": detail},
		Unavailable: []core.Capability{core.CapStart, core.CapStop, core.CapRestart, core.CapLogs, core.CapStats, core.CapSetBoot}}
}

// readableLogDrivers can be read back through the logs endpoint.
var readableLogDrivers = map[string]bool{"json-file": true, "local": true, "journald": true}

// mapState maps an inspected container to an observation (spec A3).
func mapState(id core.UnitID, in inspected, now time.Time) core.Observation {
	o := core.Observation{ID: id, ObservedAt: now, Restarts: in.RestartCount}
	st := in.State
	exit := func() *core.ExitInfo {
		code := st.ExitCode
		at, _ := time.Parse(time.RFC3339Nano, st.FinishedAt)
		return &core.ExitInfo{Reason: core.ExitCode, Code: &code, At: at}
	}
	switch st.Status {
	case "created":
		o.Phase = core.PhaseStopped
	case "running":
		o.Phase = core.PhaseRunning
		o.PID = st.Pid
		o.StartedAt, _ = time.Parse(time.RFC3339Nano, st.StartedAt)
	case "restarting":
		o.Phase = core.PhaseBackoff
		o.Exit = exit()
	case "removing":
		o.Phase = core.PhaseStopping
	case "exited":
		o.Exit = exit()
		if st.ExitCode == 0 {
			o.Phase = core.PhaseExited
		} else {
			o.Phase = core.PhaseFailed
		}
	case "dead":
		o.Phase = core.PhaseFailed
		o.Exit = exit()
	case "paused":
		o.Phase = core.PhaseUnknown
		o.ReasonCode = core.ReasonContainerPaused
		o.Message = "container is paused"
		o.Unavailable = append(o.Unavailable, core.CapStart)
	default:
		o.Phase = core.PhaseUnknown
		o.Message = "unknown container state " + st.Status
	}
	if st.OOMKilled && (o.Phase == core.PhaseFailed || o.Phase == core.PhaseBackoff) {
		o.ReasonCode = core.ReasonOOMKilled
		o.Message = "the last exit was an out-of-memory kill"
	}
	if st.Health != nil {
		switch st.Health.Status {
		case "starting":
			o.ProviderHealth = core.HealthStarting
		case "healthy":
			o.ProviderHealth = core.HealthHealthy
		case "unhealthy":
			o.ProviderHealth = core.HealthUnhealthy
		}
	}
	policy := in.HostConfig.RestartPolicy.Name
	if policy == "" {
		policy = "no"
	}
	on := policy != "no"
	onValue := policy
	if !on {
		onValue = "unless-stopped"
	}
	o.BootSetting = &core.BootSetting{Kind: "restart_policy", Value: policy, Enabled: on, OnValue: onValue, OffValue: "no"}
	driver := in.HostConfig.LogConfig.Type
	if driver != "" && !readableLogDrivers[driver] {
		o.Unavailable = append(o.Unavailable, core.CapLogs)
		o.CapabilityNotes = []core.CapabilityNote{{Capability: core.CapLogs, Code: "log_driver_unsupported", Params: map[string]string{"driver": driver}}}
	}
	o.Attributes = attributes(in)
	return o
}

// attributes are the display-only facts (no env, mounts or command line).
func attributes(in inspected) map[string]string {
	a := map[string]string{
		"image":          in.Config.Image,
		"restart_policy": in.HostConfig.RestartPolicy.Name,
		"network_mode":   in.HostConfig.NetworkMode,
		"log_driver":     in.HostConfig.LogConfig.Type,
		"created":        in.Created,
	}
	if a["restart_policy"] == "" {
		a["restart_policy"] = "no"
	}
	if len(in.ID) >= 12 {
		a["container_id"] = in.ID[:12]
	}
	var ports []string
	for cport, binds := range in.NetworkSettings.Ports {
		for _, b := range binds {
			host := b.HostIP
			if host == "" {
				host = "0.0.0.0"
			}
			ports = append(ports, fmt.Sprintf("%s:%s→%s", host, b.HostPort, cport))
		}
	}
	sort.Strings(ports)
	if len(ports) > 0 {
		a["ports"] = strings.Join(ports, ", ")
	}
	for k, v := range a {
		if v == "" {
			delete(a, k)
		}
	}
	return a
}

// controlErr turns client errors into core errors.
func controlErr(name string, err error) error {
	var ue *unavailableError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errNotFound):
		return core.Errorf(core.CodeNotFound, "container %s does not exist", name).WithHint("the container was removed or renamed; unregister the unit or recreate the container")
	case errors.As(err, &ue):
		return core.Errorf(core.CodeProviderUnavailable, "docker is unavailable: %s", ue.detail)
	}
	return err
}

// Start implements core.Provider (idempotent: a running container is fine).
func (p *Provider) Start(ctx context.Context, ref core.Ref, _ core.StartOptions) error {
	name := p.remember(ref)
	if _, err := p.c.version(ctx); err != nil {
		return controlErr(name, err)
	}
	return controlErr(name, p.c.action(ctx, "start", name, 0))
}

// Stop implements core.Provider. Without a timeout the container's own
// stop timeout applies.
func (p *Provider) Stop(ctx context.Context, ref core.Ref, opt core.StopOptions) error {
	name := p.remember(ref)
	if _, err := p.c.version(ctx); err != nil {
		return controlErr(name, err)
	}
	return controlErr(name, p.c.action(ctx, "stop", name, opt.Timeout))
}

// Restart implements core.Restarter with Docker's native restart.
func (p *Provider) Restart(ctx context.Context, ref core.Ref) error {
	name := p.remember(ref)
	if _, err := p.c.version(ctx); err != nil {
		return controlErr(name, err)
	}
	return controlErr(name, p.c.action(ctx, "restart", name, 0))
}

// SetBoot implements core.BootToggler: the container's restart policy is
// its boot setting (spec A6). On keeps a policy that already starts at
// boot, otherwise sets unless-stopped; off sets no.
func (p *Provider) SetBoot(ctx context.Context, ref core.Ref, on bool) error {
	name := p.remember(ref)
	in, err := p.c.inspect(ctx, name)
	if err != nil {
		return controlErr(name, err)
	}
	cur := in.HostConfig.RestartPolicy.Name
	if cur == "" {
		cur = "no"
	}
	target, retries := "no", 0
	if on {
		if cur != "no" {
			return nil
		}
		target = "unless-stopped"
	} else if cur == "no" {
		return nil
	}
	if target == "on-failure" {
		retries = in.HostConfig.RestartPolicy.MaximumRetryCount
	}
	return controlErr(name, p.c.updateRestartPolicy(ctx, name, target, retries))
}

// Preflight implements core.Preflighter: a missing container (or an
// unreachable daemon) is a warning. The job engine calls it only for
// principals allowed to make the change.
func (p *Provider) Preflight(ctx context.Context, raw core.RawSpec) []core.PreflightIssue {
	name := containerOf(raw)
	if name == "" {
		return nil
	}
	if _, err := p.c.version(ctx); err != nil {
		detail := err.Error()
		var ue *unavailableError
		if errors.As(err, &ue) {
			detail = ue.detail
		}
		return []core.PreflightIssue{{Code: "docker_unavailable", Field: "spec.docker.container", Message: "docker is unavailable", Params: map[string]string{"detail": detail}}}
	}
	if _, err := p.c.inspect(ctx, strings.TrimPrefix(name, "/")); errors.Is(err, errNotFound) {
		return []core.PreflightIssue{{Code: "container_missing", Field: "spec.docker.container", Message: "container does not exist", Params: map[string]string{"container": name}}}
	}
	return nil
}

// Stats implements core.Statser: a one-shot sample; the CPU percentage is
// computed against the previous sample with Docker's formula.
func (p *Provider) Stats(ctx context.Context, ref core.Ref) (core.Stats, error) {
	name := p.remember(ref)
	s, err := p.c.stats(ctx, name)
	if err != nil {
		return core.Stats{}, controlErr(name, err)
	}
	now := p.opts.Clock.Now()
	out := core.Stats{Time: now, CPUSeconds: float64(s.CPUStats.CPUUsage.TotalUsage) / 1e9, Processes: s.PidsStats.Current}
	mem := s.MemoryStats.Usage
	cache := s.MemoryStats.Stats["inactive_file"]
	if cache == 0 {
		cache = s.MemoryStats.Stats["cache"]
	}
	if cache < mem {
		mem -= cache
	}
	out.RSSBytes = mem
	p.mu.Lock()
	prev, ok := p.prev[ref.ID]
	p.prev[ref.ID] = s
	p.mu.Unlock()
	if ok {
		cpuDelta := float64(s.CPUStats.CPUUsage.TotalUsage) - float64(prev.CPUStats.CPUUsage.TotalUsage)
		sysDelta := float64(s.CPUStats.SystemUsage) - float64(prev.CPUStats.SystemUsage)
		cpus := s.CPUStats.OnlineCPUs
		if cpus == 0 {
			cpus = 1
		}
		if cpuDelta > 0 && sysDelta > 0 {
			out.CPUPercent = cpuDelta / sysDelta * float64(cpus) * 100
		}
	}
	return out, nil
}

// OwnsProcess implements core.ProcessOwner: the process's cgroup names
// the container (".../docker-<id>.scope" with the systemd cgroup driver,
// ".../docker/<id>" with cgroupfs), which covers processes started with
// docker exec too (SPEC-0008, GPU memory by service).
func (p *Provider) OwnsProcess(ctx context.Context, ref core.Ref, proc core.ProcessInfo) bool {
	if proc.Cgroup == "" {
		return false
	}
	in, err := p.c.inspect(ctx, strings.TrimPrefix(containerOf(ref.Spec), "/"))
	if err != nil || len(in.ID) < 12 || !in.State.Running {
		return false
	}
	return containerCgroup(proc.Cgroup, in.ID)
}

// containerCgroup reports whether a cgroup path belongs to the container
// with the full id.
func containerCgroup(cg, id string) bool {
	for _, seg := range strings.Split(cg, "/") {
		if seg == id || seg == "docker-"+id+".scope" {
			return true
		}
	}
	return false
}

// DiscoveryChanges implements core.DiscoveryNotifier.
func (p *Provider) DiscoveryChanges() <-chan struct{} { return p.discover }

func (p *Provider) notifyDiscovery() {
	select {
	case p.discover <- struct{}{}:
	default:
	}
}

// Discover implements core.Discoverer: every container, exited ones
// included, with the whitelisted attributes of the detail panel and the
// suggested spec (A6: enabled follows the restart policy). It only lists
// and inspects; nothing is changed.
func (p *Provider) Discover(ctx context.Context) ([]core.Discovered, error) {
	if _, err := p.c.version(ctx); err != nil {
		return nil, discoverError(err)
	}
	list, err := p.c.list(ctx)
	if err != nil {
		return nil, discoverError(err)
	}
	now := p.opts.Clock.Now()
	out := make([]core.Discovered, 0, len(list))
	for _, l := range list {
		if len(l.Names) == 0 {
			continue
		}
		name := strings.TrimPrefix(l.Names[0], "/")
		in, err := p.c.inspect(ctx, name)
		if errors.Is(err, errNotFound) {
			continue // removed while we looked
		}
		if err != nil {
			return nil, discoverError(err)
		}
		o := mapState(core.UnitID{}, in, now)
		attrs := map[string]string{"state": in.State.Status}
		for _, k := range []string{"image", "ports", "restart_policy", "log_driver", "container_id"} {
			if v := o.Attributes[k]; v != "" {
				attrs[k] = v
			}
		}
		out = append(out, core.Discovered{
			Provider: Kind, Name: name, Ref: map[string]any{"container": name}, Phase: o.Phase,
			Suggested:     map[string]any{"enabled": o.BootSetting.Enabled, "docker": map[string]any{"container": name}},
			SuggestedName: strings.ToLower(name), Attributes: attrs,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// discoverError gives a daemon failure the reason code unit status uses.
func discoverError(err error) error {
	detail := err.Error()
	var ue *unavailableError
	if errors.As(err, &ue) {
		detail = ue.detail
	}
	return &core.ReasonError{Code: core.ReasonDockerUnavailable, Params: map[string]string{"cause": classify(err), "detail": detail}, Err: err}
}
