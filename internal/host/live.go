package host

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// Live refresh (SPEC-0009): an on-demand sampler, separate from the
// recording one, for pages that want current values faster than every 5
// seconds. It runs only while at least one subscriber asks for an interval
// below the recording interval, at the fastest interval asked for, and
// stops LiveLinger after the last such subscriber left. It reads only the
// cheap sources (CollectFast); disk capacity, temperatures and power keep
// the latest values of the recording sampler, with their sample time. It
// never touches the recording: the hour in memory, the minutes in SQLite
// and the host.sample events (which the alert rules read) stay as they
// are.

// Limits of a requested refresh interval.
const (
	MinLiveInterval = 100 * time.Millisecond
	MaxLiveInterval = 60 * time.Second
	// MinGPULiveInterval is the fastest the GPUs are read: nvidia-smi costs
	// CPU, and the cards average their utilisation over a few hundred ms.
	MinGPULiveInterval = 500 * time.Millisecond
	// LiveLinger is how long the live sampler keeps running after its last
	// subscriber left (a page reload or a tab switch comes back at once).
	LiveLinger = 10 * time.Second
)

// ClampInterval limits a requested refresh interval to
// MinLiveInterval–MaxLiveInterval.
func ClampInterval(d time.Duration) time.Duration {
	return min(max(d, MinLiveInterval), MaxLiveInterval)
}

// slowCategories are the series the live sampler does not read: they keep
// the recording sampler's latest values.
var slowCategories = map[string]bool{"disk": true, "temp": true, "power": true}

// LiveSample is one sample of the live sampler.
type LiveSample struct {
	Time time.Time
	// Values has every series key: the cheap ones read at Time, the others
	// as last read (see SampledAt).
	Values map[string]float64
	// SampledAt gives, by category (disk, temp, power, gpu), when the
	// values that were not read at Time were read.
	SampledAt map[string]time.Time
}

// LiveStatus is the live sampler's state, in GET /host.
type LiveStatus struct {
	Running bool `json:"running"`
	// Interval is the sampling interval while running ("100ms").
	Interval string `json:"interval,omitempty"`
	// Subscribers counts the connections asking for an interval below the
	// recording one.
	Subscribers int `json:"subscribers"`
	// GPUInterval is the period of the extra nvidia-smi while it runs.
	GPUInterval    string  `json:"gpu_interval,omitempty"`
	LastDurationMS float64 `json:"last_duration_ms"`
	Samples        uint64  `json:"samples"`
}

// LiveSub receives live samples every Interval until Close. A slow reader
// misses samples: C holds only the latest one.
type LiveSub struct {
	s        *Service
	interval time.Duration
	ch       chan LiveSample
	last     time.Time // guarded by s.lmu
	closed   bool      // guarded by s.lmu
}

// C returns the delivery channel; it is closed by Close.
func (l *LiveSub) C() <-chan LiveSample { return l.ch }

// Interval is the subscription's interval.
func (l *LiveSub) Interval() time.Duration { return l.interval }

// Close ends the subscription. It is safe to call more than once.
func (l *LiveSub) Close() {
	s := l.s
	s.lmu.Lock()
	defer s.lmu.Unlock()
	if l.closed {
		return
	}
	l.closed = true
	delete(s.live.subs, l)
	close(l.ch)
	s.updateLiveLocked()
}

// liveState is guarded by Service.lmu.
type liveState struct {
	subs     map[*LiveSub]struct{}
	ctx      context.Context // Run's; nil while not running
	running  bool
	interval time.Duration
	cancel   context.CancelFunc
	reset    chan time.Duration
	linger   core.Timer
	gen      uint64 // invalidates a linger timer that fires late
	wg       sync.WaitGroup
	// gpuInterval is the extra nvidia-smi's period while it runs, set by
	// gpuOwner (the live loop's GPU reader).
	gpuInterval  time.Duration
	gpuOwner     *liveGPUs
	lastDuration time.Duration
	samples      uint64
}

// SubscribeLive registers a consumer of live samples every interval
// (clamped to MinLiveInterval–MaxLiveInterval). Only intervals below the
// recording interval are live: for others, and on systems where host
// sampling is not supported, ok is false and the caller uses host.sample.
// The caller must Close the subscription.
func (s *Service) SubscribeLive(interval time.Duration) (sub *LiveSub, ok bool) {
	interval = ClampInterval(interval)
	if !supported || interval >= s.o.Interval {
		return nil, false
	}
	sub = &LiveSub{s: s, interval: interval, ch: make(chan LiveSample, 1)}
	s.lmu.Lock()
	defer s.lmu.Unlock()
	s.live.subs[sub] = struct{}{}
	s.updateLiveLocked()
	return sub, true
}

// LiveStatus returns the live sampler's state.
func (s *Service) LiveStatus() LiveStatus {
	s.lmu.Lock()
	defer s.lmu.Unlock()
	l := &s.live
	st := LiveStatus{Running: l.running, Subscribers: len(l.subs), Samples: l.samples,
		LastDurationMS: float64(l.lastDuration.Microseconds()) / 1000}
	if l.running {
		st.Interval = l.interval.String()
		if l.gpuInterval > 0 {
			st.GPUInterval = l.gpuInterval.String()
		}
	}
	return st
}

func (s *Service) linger() time.Duration {
	if s.o.LiveLinger > 0 {
		return s.o.LiveLinger
	}
	return LiveLinger
}

// updateLiveLocked starts, retunes or (after the linger) stops the live
// sampler for the current subscribers.
func (s *Service) updateLiveLocked() {
	l := &s.live
	var fastest time.Duration
	for sub := range l.subs {
		if fastest == 0 || sub.interval < fastest {
			fastest = sub.interval
		}
	}
	if fastest == 0 {
		if l.running && l.linger == nil {
			gen := l.gen
			l.linger = s.o.Clock.AfterFunc(s.linger(), func() { s.lingerDone(gen) })
		}
		return
	}
	if l.linger != nil {
		l.linger.Stop()
		l.linger = nil
		l.gen++
	}
	if l.ctx == nil {
		return // started by Run
	}
	if !l.running {
		s.startLiveLocked(fastest)
		return
	}
	if fastest != l.interval {
		l.interval = fastest
		select {
		case <-l.reset:
		default:
		}
		l.reset <- fastest
	}
}

func (s *Service) lingerDone(gen uint64) {
	s.lmu.Lock()
	defer s.lmu.Unlock()
	l := &s.live
	if gen != l.gen || len(l.subs) > 0 {
		return
	}
	l.linger = nil
	s.stopLiveLocked()
}

func (s *Service) startLiveLocked(interval time.Duration) {
	l := &s.live
	ctx, cancel := context.WithCancel(l.ctx)
	l.running, l.interval, l.cancel = true, interval, cancel
	l.reset = make(chan time.Duration, 1)
	reset := l.reset
	core.GoLoop(ctx, &l.wg, "host.live", func(ctx context.Context) { s.liveLoop(ctx, interval, reset) })
	s.o.Logger.Debug("live host sampler started", "interval", interval)
}

func (s *Service) stopLiveLocked() {
	l := &s.live
	if l.linger != nil {
		l.linger.Stop()
		l.linger = nil
	}
	l.gen++
	if !l.running {
		return
	}
	l.cancel()
	l.running, l.interval, l.cancel = false, 0, nil
	l.gpuInterval, l.gpuOwner = 0, nil
	s.o.Logger.Debug("live host sampler stopped")
}

// startLive is called by Run: subscribers that came first are served now.
func (s *Service) startLive(ctx context.Context) {
	s.lmu.Lock()
	defer s.lmu.Unlock()
	s.live.ctx = ctx
	s.updateLiveLocked()
}

// endLive is called when Run ends: it stops the live sampler and waits
// for it.
func (s *Service) endLive() {
	s.lmu.Lock()
	s.live.ctx = nil
	s.stopLiveLocked()
	s.lmu.Unlock()
	s.live.wg.Wait()
}

// liveLoop samples every interval until ctx ends; reset retunes it.
func (s *Service) liveLoop(ctx context.Context, interval time.Duration, reset <-chan time.Duration) {
	col := NewCollector(CollectorOptions{ProcRoot: s.col.o.ProcRoot, SysRoot: s.col.o.SysRoot, NetExclude: s.col.o.NetExclude})
	col.CollectFast(s.o.Clock.Now()) // the baseline of the rates
	g := &liveGPUs{s: s}
	defer g.stop()
	g.tune(ctx, interval)
	t := s.o.Clock.NewTicker(interval)
	defer func() { t.Stop() }()
	for {
		select {
		case <-ctx.Done():
			return
		case d := <-reset:
			t.Stop()
			t = s.o.Clock.NewTicker(d)
			interval = d
			g.tune(ctx, d)
		case <-t.C():
			s.liveTick(col, g, interval)
		}
	}
}

// liveTick takes one live sample and hands it to the subscribers due.
func (s *Service) liveTick(col *Collector, g *liveGPUs, interval time.Duration) {
	start := s.o.Clock.Now()
	r, _ := col.CollectFast(start)
	values := flatten(r, nil)
	gpus, gpuAt := g.read(start, interval)
	s.mu.Lock()
	slow, slowAt := s.latestValues, s.latest.Time
	s.mu.Unlock()
	at := map[string]time.Time{}
	for k, v := range slow {
		if m, ok := MetricOf(k); ok && slowCategories[m.Category] {
			values[k] = v
			at[m.Category] = slowAt
		}
	}
	if len(gpus) > 0 {
		n := len(values)
		for k, v := range flatten(Reading{}, gpus) {
			values[k] = v
		}
		if len(values) > n {
			at["gpu"] = gpuAt
		}
	}
	sample := LiveSample{Time: start, Values: values, SampledAt: at}
	took := s.o.Clock.Now().Sub(start)

	s.lmu.Lock()
	defer s.lmu.Unlock()
	s.live.samples++
	s.live.lastDuration = took
	for sub := range s.live.subs {
		if !sub.last.IsZero() && start.Sub(sub.last) < sub.interval-interval/2 {
			continue
		}
		sub.last = start
		select { // keep only the latest
		case <-sub.ch:
		default:
		}
		sub.ch <- sample
	}
}

// liveGPUs reads the GPUs for the live sampler, never faster than
// MinGPULiveInterval: an extra nvidia-smi at that period while needed, and
// the other collectors (AMD sysfs) at the same period. It is used by the
// live loop only.
type liveGPUs struct {
	s        *Service
	interval time.Duration
	reader   *NvidiaCollector
	cancel   context.CancelFunc
	done     chan struct{}
	readAt   time.Time
	gpus     []GPU
	at       time.Time
}

// nvidiaActive reports whether the main NVIDIA reader handles cards.
func (s *Service) nvidiaActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nvidia != nil && s.probed && slices.ContainsFunc(s.gpus, func(g GPUCollector) bool { return g == GPUCollector(s.nvidia) })
}

// tune sets the GPU period for a live interval and (re)starts the extra
// nvidia-smi when it would be faster than the main one.
func (g *liveGPUs) tune(ctx context.Context, interval time.Duration) {
	iv := max(interval, MinGPULiveInterval)
	if iv == g.interval {
		return
	}
	g.stop()
	g.interval = iv
	s := g.s
	if !s.nvidiaActive() || iv >= s.nvidia.interval() {
		return
	}
	r := s.nvidia.liveReader(iv)
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	g.reader, g.cancel, g.done = r, cancel, done
	go func() { defer close(done); r.Run(rctx) }()
	s.lmu.Lock()
	s.live.gpuInterval, s.live.gpuOwner = iv, g
	s.lmu.Unlock()
}

// stop ends the extra nvidia-smi and waits for it.
func (g *liveGPUs) stop() {
	if g.reader == nil {
		return
	}
	g.cancel()
	<-g.done
	g.reader, g.cancel, g.done = nil, nil, nil
	g.interval = 0
	s := g.s
	s.lmu.Lock()
	if s.live.gpuOwner == g {
		s.live.gpuInterval, s.live.gpuOwner = 0, nil
	}
	s.lmu.Unlock()
}

// read returns the GPUs and when their values were read, refreshed at
// most every GPU period.
func (g *liveGPUs) read(now time.Time, interval time.Duration) ([]GPU, time.Time) {
	if !g.readAt.IsZero() && now.Sub(g.readAt) < g.interval-interval/2 {
		return g.gpus, g.at
	}
	g.readAt = now
	gpus := g.s.currentGPUs()
	at := now
	if g.s.nvidiaActive() {
		main := g.s.nvidia.lastOutput()
		if g.reader != nil {
			if t, ok := overlayNvidia(gpus, g.reader); ok {
				main = t
			}
		}
		if !main.IsZero() && main.Before(at) {
			at = main
		}
	}
	g.gpus, g.at = gpus, at
	return gpus, at
}
