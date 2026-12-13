package host

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/events"
	"github.com/Aimang2002/elysian/internal/stats"
)

// Defaults of Options.
const (
	DefaultInterval  = 5 * time.Second
	DefaultKeep      = time.Hour
	DefaultRetention = 30 * 24 * time.Hour
	pruneEvery       = time.Hour
)

// UnitUsage is one managed unit's latest resource sample (from the
// per-unit stats sampler), for GET /host/top.
type UnitUsage struct {
	Unit       string
	CPUPercent float64 // 100 = one core
	RSSBytes   uint64
}

// Options configures the host service.
type Options struct {
	// ProcRoot and SysRoot replace /proc and /sys (host.proc_root,
	// host.sys_root); NvidiaSMI is the nvidia-smi executable
	// (host.nvidia_smi; empty: from the PATH); NetExclude are interface
	// patterns to leave out (host.net_exclude; nil: DefaultNetExclude);
	// StatfsFile makes disk sizes come from a fixture file
	// (host.statfs_file).
	ProcRoot   string
	SysRoot    string
	NvidiaSMI  string
	NetExclude []string
	StatfsFile string
	// Statfs overrides how file systems are measured (tests).
	Statfs func(mount string) (core.DiskUsage, bool)
	// Interval between samples [5s]; Keep is the in-memory window [1h];
	// Retention is how long minutes and aggregates stay in the store [30d]
	// (retention.metrics).
	Interval  time.Duration
	Keep      time.Duration
	Retention time.Duration
	Store     core.HostMetricsStore
	Bus       *events.Bus
	Clock     core.Clock
	Logger    *slog.Logger
	// Attribute maps process ids to unit ids (GPU memory by service).
	Attribute func(ctx context.Context, pids []int) map[int]string
	// Units returns the managed units' latest usage (GET /host/top).
	Units func() []UnitUsage
	// Storage is the data disk's guard (SPEC-0013 A5; nil: always ok):
	// below its low mark the minutes are not written.
	Storage core.StorageGuard
	// Nvidia overrides the NVIDIA reader's timing (tests); its Path,
	// Clock, Logger and Attribute are filled in.
	Nvidia NvidiaOptions
	// GPUCollectors replaces the default probe order NVIDIA, AMD, other
	// (tests).
	GPUCollectors []GPUCollector
	// LiveLinger replaces LiveLinger (tests).
	LiveLinger time.Duration
}

// Sample is one point of every series.
type Sample struct {
	Time   time.Time
	Values map[string]float64
}

// Service samples the host every Interval, keeps the samples and minute
// aggregates and answers the /host queries. Run starts it. While someone
// asks for faster values (SubscribeLive), a separate live sampler runs too
// (SPEC-0009).
type Service struct {
	o      Options
	col    *Collector
	nvidia *NvidiaCollector
	gpus   []GPUCollector

	mu         sync.Mutex
	probed     bool
	have       bool
	latest     Reading
	latestGPUs []GPU
	// latestValues are the series values of the latest sample (never
	// changed once set: the live sampler uses them after releasing mu).
	latestValues map[string]float64
	gpuDetected  bool
	health       SamplerHealth
	ring         []Sample // oldest first, at most keepN
	// seed are the stored minutes of the hour before the first sample,
	// read at start-up (SPEC-0019 3.3); only the 1h series reads them.
	seed      []Sample
	keepN     int
	acc       minuteAcc
	lastPrune time.Time

	// lmu guards live; it is never held together with mu.
	lmu  sync.Mutex
	live liveState

	// rmu guards roll and cache (SPEC-0019); never held together with mu.
	rmu   sync.Mutex
	roll  map[time.Duration]*rollMem
	cache map[string]cachedSeries
}

// New creates the service.
func New(o Options) *Service {
	if o.Clock == nil {
		o.Clock = core.SystemClock{}
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Interval <= 0 {
		o.Interval = DefaultInterval
	}
	if o.Keep <= 0 {
		o.Keep = DefaultKeep
	}
	if o.Retention <= 0 {
		o.Retention = DefaultRetention
	}
	statfs := o.Statfs
	if statfs == nil && o.StatfsFile != "" {
		statfs = StatfsFile(o.StatfsFile)
	}
	if statfs == nil {
		statfs = func(m string) (core.DiskUsage, bool) {
			d := stats.SampleDisk([]string{m})
			if len(d) == 0 {
				return core.DiskUsage{}, false
			}
			return d[0], true
		}
	}
	s := &Service{o: o, keepN: int(o.Keep / o.Interval),
		col: NewCollector(CollectorOptions{ProcRoot: o.ProcRoot, SysRoot: o.SysRoot, NetExclude: o.NetExclude, Statfs: statfs})}
	s.health = SamplerHealth{State: "starting", Errors: []SourceError{}}
	s.live.subs = map[*LiveSub]struct{}{}
	s.roll = map[time.Duration]*rollMem{}
	s.cache = map[string]cachedSeries{}
	if o.GPUCollectors != nil {
		s.gpus = o.GPUCollectors
	} else {
		no := o.Nvidia
		no.Path, no.Clock, no.Logger, no.Attribute = o.NvidiaSMI, o.Clock, o.Logger, o.Attribute
		if no.Interval <= 0 {
			no.Interval = o.Interval
		}
		s.nvidia = NewNvidiaCollector(no)
		s.gpus = []GPUCollector{s.nvidia, &AMDCollector{}, &OtherCollector{}}
	}
	return s
}

// Supported reports whether host sampling works on this system (Linux).
func Supported() bool { return supported }

// Interval returns the sampling interval.
func (s *Service) Interval() time.Duration { return s.o.Interval }

// probe assigns the DRM cards to the GPU collectors (once).
func (s *Service) probe() []GPUCollector {
	cards := ListCards(s.col.o.SysRoot)
	var active []GPUCollector
	for _, g := range s.gpus {
		var ok bool
		cards, ok = g.Probe(cards)
		if ok {
			active = append(active, g)
		}
	}
	s.mu.Lock()
	s.probed = true
	s.gpuDetected = len(active) > 0
	s.mu.Unlock()
	return active
}

// Run samples until ctx is done. On systems other than Linux it returns
// at once.
func (s *Service) Run(ctx context.Context) {
	if !supported {
		return
	}
	active := s.probe()
	s.mu.Lock()
	s.gpus = active
	s.mu.Unlock()
	// The GPU collectors and the live sampler end with this run, also
	// when it panics (it runs again, SPEC-0013 A6).
	gctx, stopGPUs := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() { stopGPUs(); wg.Wait() }()
	for _, g := range active {
		core.GoLoop(gctx, &wg, "host.gpu", g.Run)
	}
	s.initHistory(ctx)
	t := s.o.Clock.NewTicker(s.o.Interval)
	defer t.Stop()
	s.SampleOnce(ctx)
	s.startLive(ctx)
	defer s.endLive()
	for {
		select {
		case <-ctx.Done():
			s.flushMinute()
			return
		case <-t.C():
			s.SampleOnce(ctx)
		}
	}
}

func (s *Service) currentGPUs() []GPU {
	s.mu.Lock()
	cols := s.gpus
	probed := s.probed
	s.mu.Unlock()
	out := []GPU{}
	if !probed {
		return out
	}
	for _, g := range cols {
		out = append(out, g.GPUs()...)
	}
	return out
}

// SampleOnce takes one sample now: it updates the current values, the
// hour in memory and the minute being built (writing the previous minute
// to the store when it is over), and publishes host.sample.
func (s *Service) SampleOnce(ctx context.Context) {
	start := s.o.Clock.Now()
	r, errs := s.col.Collect(start)
	gpus := s.currentGPUs()
	values := flatten(r, gpus)
	took := s.o.Clock.Now().Sub(start)
	if errs == nil {
		errs = []SourceError{}
	}
	s.mu.Lock()
	s.have = true
	s.latest, s.latestGPUs, s.latestValues = r, gpus, values
	s.health.LastSampleAt, s.health.LastDurationMS, s.health.Errors = start, float64(took.Microseconds())/1000, errs
	s.health.Samples++
	s.health.State = "ok"
	if len(errs) > 0 {
		s.health.State = "degraded"
	}
	s.ring = append(s.ring, Sample{Time: start, Values: values})
	if over := len(s.ring) - s.keepN; over > 0 {
		s.ring = append(s.ring[:0:0], s.ring[over:]...)
	}
	done, finished := s.acc.add(start, values)
	prune := s.o.Store != nil && start.Sub(s.lastPrune) >= pruneEvery
	if prune {
		s.lastPrune = start
	}
	s.mu.Unlock()
	if finished && s.o.Store != nil {
		s.save(ctx, done)
		s.closeBuckets(ctx, Step10m, done.minute.Add(time.Minute))
	}
	if prune {
		cut := start.Add(-s.o.Retention)
		if n, err := s.o.Store.PruneHostMinutes(ctx, cut); err != nil {
			s.o.Logger.Warn("prune host minutes", "err", err)
		} else if n > 0 {
			s.o.Logger.Debug("pruned host minutes", "rows", n)
		}
		if _, err := s.o.Store.PruneHostRollups(ctx, cut); err != nil {
			s.o.Logger.Warn("prune host aggregates", "err", err)
		}
		s.rmu.Lock()
		for step, rm := range s.roll {
			if rm != nil {
				s.trimLocked(step, start)
			}
		}
		s.rmu.Unlock()
	}
	if s.o.Bus != nil {
		data := make(map[string]any, len(values))
		for k, v := range values {
			data[k] = v
		}
		s.o.Bus.PublishTransient(core.Event{Type: core.EventHostSample, Time: start,
			Data: map[string]any{"time": start.UTC().Format(time.RFC3339Nano), "values": data}})
	}
}

func (s *Service) save(ctx context.Context, m minuteData) {
	if core.StorageLevelOf(s.o.Storage) >= core.StorageLow {
		return // the resource history is the first thing to give up on a full disk
	}
	data, err := m.encode()
	if err != nil {
		s.o.Logger.Warn("encode host minute", "err", err)
		return
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.o.Store.SaveHostMinute(wctx, core.HostMinute{Minute: m.minute, Data: data}); err != nil {
		s.o.Logger.Warn("save host minute", "err", err)
	}
}

// flushMinute writes the minute being built (at shutdown).
func (s *Service) flushMinute() {
	s.mu.Lock()
	m, ok := s.acc.take()
	s.mu.Unlock()
	if ok && s.o.Store != nil {
		s.save(context.Background(), m)
	}
}

// Snapshot is GET /host.
func (s *Service) Snapshot() Snapshot {
	live := s.LiveStatus()
	if !supported {
		return Snapshot{Supported: false, Interval: s.o.Interval.String(), Disks: []Disk{}, DiskIO: []DiskIO{}, Network: []NetIf{},
			Temperatures: []Temperature{}, Power: Power{Batteries: []Battery{}}, GPUs: []GPU{}, Sampler: SamplerHealth{State: "unsupported", Errors: []SourceError{}},
			Live: live}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := Snapshot{Supported: true, Interval: s.o.Interval.String(), Disks: []Disk{}, DiskIO: []DiskIO{}, Network: []NetIf{},
		Temperatures: []Temperature{}, Power: Power{Batteries: []Battery{}}, GPUs: []GPU{}, Sampler: s.health, Live: live}
	out.Sampler.Errors = append([]SourceError{}, s.health.Errors...)
	if s.nvidia != nil {
		out.Sampler.NvidiaSMI = s.nvidia.Health()
	}
	if !s.have {
		return out
	}
	r := s.latest
	cpu, mem := r.CPU, r.Memory
	out.Time, out.CPU, out.Memory = r.Time, &cpu, &mem
	out.Disks, out.DiskIO, out.Network, out.Temperatures, out.Power = r.Disks, r.DiskIO, r.Network, r.Temperatures, r.Power
	out.GPUs = append([]GPU{}, s.latestGPUs...)
	out.GPUDetected = s.gpuDetected && len(out.GPUs) > 0
	out.Capabilities = Capabilities{GPU: out.GPUDetected, Battery: len(r.Power.Batteries) > 0, AC: r.Power.ACOnline != nil,
		Temperatures: len(r.Temperatures) > 0, MemoryPressure: r.Memory.PressureSomeAvg60 != nil, Swap: r.Memory.SwapTotalBytes > 0}
	return out
}

// CPUMean returns the mean total CPU percentage of the samples in the
// last window (ok false without any).
func (s *Service) CPUMean(window time.Duration) (float64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.ring) == 0 {
		return 0, false
	}
	from := s.ring[len(s.ring)-1].Time.Add(-window)
	var sum float64
	n := 0
	for i := len(s.ring) - 1; i >= 0 && s.ring[i].Time.After(from); i-- {
		if v, ok := s.ring[i].Values["cpu.total"]; ok {
			sum += v
			n++
		}
	}
	if n == 0 {
		return 0, false
	}
	return sum / float64(n), true
}

// flatten turns a reading and the GPUs into series values.
func flatten(r Reading, gpus []GPU) map[string]float64 {
	v := map[string]float64{}
	put := func(key string, p *float64) {
		if p != nil {
			v[key] = *p
		}
	}
	put("cpu.total", r.CPU.TotalPercent)
	put("cpu.user", r.CPU.UserPercent)
	put("cpu.system", r.CPU.SystemPercent)
	put("cpu.iowait", r.CPU.IOWaitPercent)
	put("cpu.steal", r.CPU.StealPercent)
	for i, c := range r.CPU.PerCore {
		v[Key("cpu.core", itoa(i))] = c
	}
	if l := r.CPU.Load; l != nil {
		v["load.1"], v["load.5"], v["load.15"] = l.One, l.Five, l.Fifteen
	}
	m := r.Memory
	if m.TotalBytes > 0 {
		v["mem.total"], v["mem.used"], v["mem.cached"], v["mem.available"] = float64(m.TotalBytes), float64(m.UsedBytes), float64(m.CachedBytes), float64(m.AvailableBytes)
		v["swap.total"], v["swap.used"] = float64(m.SwapTotalBytes), float64(m.SwapUsedBytes)
	}
	put("mem.pressure", m.PressureSomeAvg60)
	for _, d := range r.Disks {
		v[Key("disk.used", d.Mount)], v[Key("disk.total", d.Mount)] = float64(d.UsedBytes), float64(d.TotalBytes)
	}
	for _, d := range r.DiskIO {
		put(Key("diskio.read", d.Device), d.ReadBytesPerSecond)
		put(Key("diskio.write", d.Device), d.WriteBytesPerSecond)
		put(Key("diskio.busy", d.Device), d.BusyPercent)
	}
	for _, n := range r.Network {
		put(Key("net.rx", n.Interface), n.RxBytesPerSecond)
		put(Key("net.tx", n.Interface), n.TxBytesPerSecond)
	}
	for _, t := range r.Temperatures {
		v[Key("temp", t.Sensor)] = t.Celsius
	}
	if r.Power.ACOnline != nil {
		v["power.ac"] = 0
		if *r.Power.ACOnline {
			v["power.ac"] = 1
		}
	}
	for _, b := range r.Power.Batteries {
		if b.CapacityPercent != nil {
			v[Key("battery.capacity", b.Name)] = float64(*b.CapacityPercent)
		}
	}
	for _, g := range gpus {
		if g.State != GPUOK {
			continue
		}
		put(Key("gpu.util", g.ID), g.UtilizationPercent)
		put(Key("gpu.mem_used", g.ID), g.MemoryUsedBytes)
		put(Key("gpu.mem_total", g.ID), g.MemoryTotalBytes)
		put(Key("gpu.temp", g.ID), g.TemperatureCelsius)
		put(Key("gpu.power", g.ID), g.PowerWatts)
	}
	return v
}

func itoa(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return itoa(i/10) + string(rune('0'+i%10))
}

// sortedKeys returns the keys of values in display order: by metric, then
// label.
func sortedKeys(keys map[string]bool) []string {
	order := map[string]int{}
	for i, m := range Metrics {
		order[m.Name] = i
	}
	out := make([]string, 0, len(keys))
	for k := range keys {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		ni, li := SplitKey(out[i])
		nj, lj := SplitKey(out[j])
		if order[ni] != order[nj] {
			return order[ni] < order[nj]
		}
		if len(li) != len(lj) && ni == "cpu.core" {
			return len(li) < len(lj) // core 2 before core 10
		}
		return li < lj
	})
	return out
}
