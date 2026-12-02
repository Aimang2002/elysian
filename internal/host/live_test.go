package host

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// stepClock moves only on Advance, which fires the tickers and timers that
// are due (timers synchronously, in Advance's goroutine).
type stepClock struct {
	mu      sync.Mutex
	now     time.Time
	timers  []*stepTimer
	tickers []*stepTicker
}

type stepTimer struct {
	c    *stepClock
	at   time.Time
	f    func()
	done bool
}

func (t *stepTimer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	was := !t.done
	t.done = true
	return was
}

type stepTicker struct {
	c       *stepClock
	d       time.Duration
	next    time.Time
	ch      chan time.Time
	stopped bool
}

func (t *stepTicker) C() <-chan time.Time { return t.ch }
func (t *stepTicker) Stop() {
	t.c.mu.Lock()
	t.stopped = true
	t.c.mu.Unlock()
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *stepClock) AfterFunc(d time.Duration, f func()) core.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &stepTimer{c: c, at: c.now.Add(d), f: f}
	c.timers = append(c.timers, t)
	return t
}

func (c *stepClock) NewTicker(d time.Duration) core.Ticker {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &stepTicker{c: c, d: d, next: c.now.Add(d), ch: make(chan time.Time, 1)}
	c.tickers = append(c.tickers, t)
	return t
}

// running counts the running tickers with period d.
func (c *stepClock) running(d time.Duration) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.tickers {
		if !t.stopped && t.d == d {
			n++
		}
	}
	return n
}

func (c *stepClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	now := c.now
	var due []func()
	keep := c.timers[:0]
	for _, t := range c.timers {
		switch {
		case t.done:
		case !t.at.After(now):
			t.done = true
			due = append(due, t.f)
		default:
			keep = append(keep, t)
		}
	}
	c.timers = keep
	live := c.tickers[:0]
	for _, t := range c.tickers {
		if t.stopped {
			continue
		}
		if !t.next.After(now) {
			select {
			case t.ch <- now:
			default:
			}
			for !t.next.After(now) {
				t.next = t.next.Add(t.d)
			}
		}
		live = append(live, t)
	}
	c.tickers = live
	c.mu.Unlock()
	for _, f := range due {
		f()
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// drain counts what a subscription holds (at most one sample; none once
// closed).
func drain(sub *LiveSub) (LiveSample, int) {
	select {
	case ls, ok := <-sub.C():
		if !ok {
			return LiveSample{}, 0
		}
		return ls, 1
	default:
		return LiveSample{}, 0
	}
}

// The live sampler runs only while someone asks for it, at the fastest
// interval asked for; each subscriber gets samples at its own interval; it
// stops LiveLinger after the last one left (SPEC-0009 4).
func TestLiveStartStopAndFanOut(t *testing.T) {
	if !supported {
		t.Skip("host sampling is Linux only")
	}
	dir := fixture(t, "cloud")
	clk := &stepClock{now: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
	s := New(Options{ProcRoot: filepath.Join(dir, "proc"), SysRoot: filepath.Join(dir, "sys"), StatfsFile: filepath.Join(dir, "statfs"),
		Clock: clk, GPUCollectors: []GPUCollector{}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	eventually(t, "the first recorded sample", func() bool { return s.Snapshot().Sampler.Samples == 1 && clk.running(5*time.Second) == 1 })
	recordedAt := s.Snapshot().Time

	// Nobody asks: nothing runs. Intervals at or above 5 s are not live.
	if st := s.LiveStatus(); st.Running || st.Subscribers != 0 || st.Samples != 0 {
		t.Fatalf("idle: %+v", st)
	}
	for _, d := range []time.Duration{5 * time.Second, 30 * time.Second, time.Hour} {
		if _, ok := s.SubscribeLive(d); ok {
			t.Fatalf("%s must use the recorded samples", d)
		}
	}

	// One fast and one slow subscriber: sampled at the fast one's interval.
	fast, ok := s.SubscribeLive(time.Millisecond) // clamped to 100 ms
	if !ok || fast.Interval() != MinLiveInterval {
		t.Fatalf("fast %v %v", ok, fast)
	}
	slow, _ := s.SubscribeLive(time.Second)
	eventually(t, "the live ticker", func() bool { return clk.running(100*time.Millisecond) == 1 })
	if st := s.LiveStatus(); !st.Running || st.Interval != "100ms" || st.Subscribers != 2 || st.GPUInterval != "" {
		t.Fatalf("running: %+v", st)
	}
	nFast, nSlow := 0, 0
	var last LiveSample
	for i := 1; i <= 20; i++ {
		clk.Advance(100 * time.Millisecond)
		eventually(t, fmt.Sprintf("live sample %d", i), func() bool { return s.LiveStatus().Samples == uint64(i) })
		ls, n := drain(fast)
		nFast += n
		if n == 1 {
			last = ls
		}
		_, n = drain(slow)
		nSlow += n
	}
	if nFast != 20 || nSlow != 2 {
		t.Fatalf("fast got %d samples (want 20), slow %d (want 2)", nFast, nSlow)
	}
	// Cheap values read now, slow ones from the recorded sample with its time.
	if last.Values["mem.total"] == 0 || last.Values["disk.used{/}"] == 0 || !last.SampledAt["disk"].Equal(recordedAt) ||
		!last.Time.Equal(clk.Now()) {
		t.Fatalf("live sample %+v", last)
	}
	if _, has := last.SampledAt["mem"]; has {
		t.Fatal("memory is read live, it has no older sample time")
	}
	// The recording did not move.
	if snap := s.Snapshot(); snap.Sampler.Samples != 1 || !snap.Time.Equal(recordedAt) {
		t.Fatalf("the live sampler touched the recording: %+v", snap.Sampler)
	}

	// The fast one leaves: the sampler slows down to 1 s.
	fast.Close()
	fast.Close() // twice is fine
	eventually(t, "the 1 s ticker", func() bool { return clk.running(time.Second) == 1 && clk.running(100*time.Millisecond) == 0 })
	if st := s.LiveStatus(); st.Interval != "1s" || st.Subscribers != 1 {
		t.Fatalf("after the fast one left: %+v", st)
	}

	// The last one leaves: still running during the linger, stopped at 10 s.
	slow.Close()
	clk.Advance(9 * time.Second)
	if st := s.LiveStatus(); !st.Running || st.Subscribers != 0 {
		t.Fatalf("lingering: %+v", st)
	}
	// A subscriber coming back within the linger keeps it running.
	again, _ := s.SubscribeLive(250 * time.Millisecond)
	clk.Advance(5 * time.Second)
	if st := s.LiveStatus(); !st.Running || st.Interval != "250ms" {
		t.Fatalf("back within the linger: %+v", st)
	}
	again.Close()
	clk.Advance(LiveLinger - time.Millisecond)
	if !s.LiveStatus().Running {
		t.Fatal("stopped before the linger was over")
	}
	clk.Advance(time.Millisecond)
	if st := s.LiveStatus(); st.Running || st.Interval != "" {
		t.Fatalf("not stopped %s after the last subscriber left: %+v", LiveLinger, st)
	}
	eventually(t, "the live ticker to stop", func() bool {
		return clk.running(250*time.Millisecond) == 0 && clk.running(time.Second) == 0
	})
	if _, n := drain(again); n != 0 {
		t.Fatal("a closed subscription received a sample")
	}
}

// bumpStat adds to the CPU counters of a /proc/stat file (different
// amounts every call, so rates over 100 ms and over 5 s differ).
func bumpStat(t *testing.T, path string, step int) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		f := strings.Fields(line)
		if len(f) > 4 && strings.HasPrefix(f[0], "cpu") {
			for i, add := range map[int]int{1: 3 + step%7, 3: 5 + step%3, 4: step % 2} {
				n, _ := strconv.Atoi(f[i])
				f[i] = strconv.Itoa(n + add)
			}
			line = strings.Join(f, " ")
		}
		out.WriteString(line + "\n")
	}
	write(t, path, out.String())
}

// Recording is unchanged at 100 ms (SPEC-0009 4): a service with a live
// sampler at 100 ms and one without, on the same machine at the same
// instants, keep the same 5-second samples and write the same rows, one
// per minute.
func TestLiveLeavesRecordingUnchanged(t *testing.T) {
	ctx := context.Background()
	dir := copyFixture(t, "cloud")
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	clk := &manualClock{now: t0}
	newSvc := func(db string) (*Service, interface {
		HostMinutes(context.Context, time.Time, time.Time) ([]core.HostMinute, error)
	}) {
		st := openStore(t, filepath.Join(t.TempDir(), db))
		t.Cleanup(func() { _ = st.Close() })
		return New(Options{ProcRoot: filepath.Join(dir, "proc"), SysRoot: filepath.Join(dir, "sys"), StatfsFile: filepath.Join(dir, "statfs"),
			Store: st, Clock: clk, GPUCollectors: []GPUCollector{}}), st
	}
	withLive, storeA := newSvc("a.db")
	plain, storeB := newSvc("b.db")
	sub, ok := withLive.SubscribeLive(100 * time.Millisecond)
	if !ok {
		t.Fatal("no live subscription")
	}
	defer sub.Close()
	col := NewCollector(CollectorOptions{ProcRoot: filepath.Join(dir, "proc"), SysRoot: filepath.Join(dir, "sys")})
	g := &liveGPUs{s: withLive}
	const step = 100 * time.Millisecond
	end := 3*time.Minute + 5*time.Second
	got, ticks := 0, 0
	for at := time.Duration(0); at <= end; at += step {
		bumpStat(t, filepath.Join(dir, "proc", "stat"), int(at/step))
		clk.Set(t0.Add(at))
		if at%(5*time.Second) == 0 {
			withLive.SampleOnce(ctx)
			plain.SampleOnce(ctx)
		}
		withLive.liveTick(col, g, step)
		ticks++
		if ls, n := drain(sub); n == 1 {
			got++
			if at > 0 && ls.Values["cpu.total"] == 0 {
				t.Fatalf("no live CPU at %s: %v", at, ls.Values)
			}
		}
	}
	if got != ticks {
		t.Fatalf("live samples %d of %d ticks", got, ticks)
	}
	// The hour in memory: the same 5-second samples.
	a, b := withLive.ring, plain.ring
	if len(a) != int(end/(5*time.Second))+1 || !reflect.DeepEqual(a, b) {
		t.Fatalf("ring with live %d samples, without %d; equal %v", len(a), len(b), reflect.DeepEqual(a, b))
	}
	for i := 1; i < len(a); i++ {
		if a[i].Time.Sub(a[i-1].Time) != 5*time.Second {
			t.Fatalf("ring spacing %s at %d", a[i].Time.Sub(a[i-1].Time), i)
		}
	}
	if a[len(a)-1].Values["cpu.total"] == 0 {
		t.Fatal("the comparison needs moving CPU counters")
	}
	// SQLite: one row per minute, the same rows.
	rowsA, errA := storeA.HostMinutes(ctx, t0.Add(-time.Hour), t0.Add(time.Hour))
	rowsB, errB := storeB.HostMinutes(ctx, t0.Add(-time.Hour), t0.Add(time.Hour))
	if errA != nil || errB != nil || len(rowsA) != 3 || !reflect.DeepEqual(rowsA, rowsB) {
		t.Fatalf("minutes with live %d, without %d (want 3, equal): %v %v", len(rowsA), len(rowsB), errA, errB)
	}
	for i, r := range rowsA {
		if !r.Minute.Equal(t0.Add(time.Duration(i) * time.Minute)) {
			t.Fatalf("row %d minute %s", i, r.Minute)
		}
	}
}

// smiProcs lists the -lms periods of the running processes of one fake
// nvidia-smi (found by its unique path in /proc).
func smiProcs(t *testing.T, smi string) []string {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err != nil {
			continue
		}
		args := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
		if !slices.Contains(args, smi) {
			continue
		}
		if i := slices.Index(args, "-lms"); i >= 0 && i+1 < len(args) {
			out = append(out, args[i+1])
		}
	}
	slices.Sort(out)
	return out
}

// The GPUs are read live at 500 ms at the fastest, by an extra nvidia-smi
// that exists only while a fast subscriber does (SPEC-0009 3.2, 4).
func TestLiveGPUExtraReader(t *testing.T) {
	if !supported {
		t.Skip("host sampling is Linux only")
	}
	smi, _ := fakeSMI(t, "ok")
	s := runService(t, "owner", smi, func(o *Options) {
		o.Interval, o.Nvidia.Interval, o.Nvidia.StaleAfter, o.LiveLinger = 2*time.Second, 2*time.Second, 10*time.Second, 150*time.Millisecond
	})
	waitGPUs(t, s, "ok", func(g []GPU) bool { n, ok := byID(g, "nvidia0"); return ok && n.State == GPUOK })
	procs := func(want ...string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for !slices.Equal(smiProcs(t, smi), want) {
			if time.Now().After(deadline) {
				t.Fatalf("nvidia-smi processes %v, want %v", smiProcs(t, smi), want)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	procs("2000") // the recording reader only

	sub, _ := s.SubscribeLive(100 * time.Millisecond)
	procs("2000", "500") // floored at 500 ms
	if st := s.LiveStatus(); st.Interval != "100ms" || st.GPUInterval != "500ms" {
		t.Fatalf("status %+v", st)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		ls := <-sub.C()
		if ls.Values["gpu.util{nvidia0}"] == 23 && !ls.SampledAt["gpu"].IsZero() && ls.Values["mem.total"] > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no live GPU values: %+v", ls)
		}
	}
	// A slower fastest interval restarts it at that period.
	slower, _ := s.SubscribeLive(800 * time.Millisecond)
	sub.Close()
	procs("2000", "800")
	// Nobody left: after the linger only the recording reader runs.
	slower.Close()
	procs("2000")
	eventually(t, "the live sampler to stop", func() bool { st := s.LiveStatus(); return !st.Running && st.GPUInterval == "" })
}

func TestClampInterval(t *testing.T) {
	for in, want := range map[time.Duration]time.Duration{
		time.Nanosecond: MinLiveInterval, 100 * time.Millisecond: 100 * time.Millisecond, 250 * time.Millisecond: 250 * time.Millisecond,
		time.Minute: time.Minute, time.Hour: MaxLiveInterval,
	} {
		if got := ClampInterval(in); got != want {
			t.Errorf("ClampInterval(%s) = %s, want %s", in, got, want)
		}
	}
}

// The cheap read leaves out disks, temperatures and power.
func TestCollectFast(t *testing.T) {
	dir := fixture(t, "owner")
	c := NewCollector(CollectorOptions{ProcRoot: filepath.Join(dir, "proc"), SysRoot: filepath.Join(dir, "sys"),
		Statfs: func(string) (core.DiskUsage, bool) {
			t.Fatal("statfs in the cheap read")
			return core.DiskUsage{}, false
		}})
	r, errs := c.CollectFast(time.Now())
	if len(errs) != 0 || r.Memory.TotalBytes == 0 || r.CPU.Cores == 0 || len(r.Network) == 0 || len(r.DiskIO) == 0 {
		t.Fatalf("cheap read %+v %v", r, errs)
	}
	if len(r.Disks) != 0 || len(r.Temperatures) != 0 || r.Power.ACOnline != nil || len(r.Power.Batteries) != 0 {
		t.Fatalf("slow sources in the cheap read: %+v", r)
	}
}

// BenchmarkCollectFast measures one live sample's read (SPEC-0009: under
// 2 ms).
func BenchmarkCollectFast(b *testing.B) {
	dir, _ := filepath.Abs(filepath.Join("..", "..", "testdata", "host", "owner"))
	c := NewCollector(CollectorOptions{ProcRoot: filepath.Join(dir, "proc"), SysRoot: filepath.Join(dir, "sys")})
	now := time.Now()
	for b.Loop() {
		now = now.Add(100 * time.Millisecond)
		c.CollectFast(now)
	}
}
