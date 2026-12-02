package host

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/store/sqlite"
)

// manualClock: Now moves only when the test says; tickers never fire.
type manualClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualClock) Set(t time.Time) {
	c.mu.Lock()
	c.now = t
	c.mu.Unlock()
}

func (c *manualClock) AfterFunc(d time.Duration, f func()) core.Timer { return time.AfterFunc(d, f) }

type idleTicker struct{ ch chan time.Time }

func (t idleTicker) C() <-chan time.Time { return t.ch }
func (idleTicker) Stop()                 {}

func (c *manualClock) NewTicker(time.Duration) core.Ticker {
	return idleTicker{ch: make(chan time.Time)}
}

// sampledService is a service on the cloud fixture driven by SampleOnce
// with a manual clock (no GPU collectors, no background loop).
func sampledService(t *testing.T, store core.HostMetricsStore, clk *manualClock) *Service {
	t.Helper()
	dir := fixture(t, "cloud")
	return New(Options{ProcRoot: filepath.Join(dir, "proc"), SysRoot: filepath.Join(dir, "sys"), StatfsFile: filepath.Join(dir, "statfs"),
		Store: store, Clock: clk, GPUCollectors: []GPUCollector{}})
}

func openStore(t *testing.T, path string) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(context.Background(), path, core.SystemClock{})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestMinutesGapsRestartAndPrune(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ops.db")
	st := openStore(t, dbPath)
	t0 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	clk := &manualClock{now: t0}
	s := sampledService(t, st, clk)
	sample := func(at time.Time) {
		clk.Set(at)
		s.SampleOnce(ctx)
	}
	// Minutes 0-2 sampled every 5 s; then the panel is down for minutes
	// 3-5; minute 6 after a restart (a new service on the same store).
	for sec := 0; sec < 180; sec += 5 {
		sample(t0.Add(time.Duration(sec) * time.Second))
	}
	sample(t0.Add(3 * time.Minute)) // closes minute 2
	s.flushMinute()                 // shutdown writes the partial minute 3
	_ = st.Close()

	st = openStore(t, dbPath)
	defer st.Close()
	s = sampledService(t, st, clk)
	for sec := 0; sec <= 60; sec += 5 {
		sample(t0.Add(6*time.Minute + time.Duration(sec)*time.Second))
	}
	clk.Set(t0.Add(8 * time.Minute))
	res, err := s.SeriesFor(ctx, Range6h, []string{"mem"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Interval != "1m" {
		t.Fatalf("interval %s", res.Interval)
	}
	// Points: minutes 0, 1, 2, 3, a null gap point at minute 4, minute 6.
	want := []int64{t0.Unix(), t0.Add(time.Minute).Unix(), t0.Add(2 * time.Minute).Unix(), t0.Add(3 * time.Minute).Unix(),
		t0.Add(4 * time.Minute).Unix(), t0.Add(6 * time.Minute).Unix()}
	if len(res.Times) != len(want) {
		t.Fatalf("times %v, want %v", res.Times, want)
	}
	for i := range want {
		if res.Times[i] != want[i] {
			t.Fatalf("times %v, want %v", res.Times, want)
		}
	}
	var total *Series
	for i := range res.Series {
		if res.Series[i].Key == "mem.total" {
			total = &res.Series[i]
		}
		if m, _ := MetricOf(res.Series[i].Key); m.Category != "mem" {
			t.Fatalf("category filter let %s through", res.Series[i].Key)
		}
	}
	if total == nil || total.Unit != UnitBytes || total.Interval != "1m" || total.Max == nil {
		t.Fatalf("mem.total %+v", total)
	}
	if total.Values[4] != nil || total.Values[3] == nil || total.Values[5] == nil || *total.Values[0] != 2014000*1024 {
		t.Fatalf("the gap must be null and the history kept across the restart: %v", total.Values)
	}
	// 1h comes from the 5-second samples of the running service only.
	clk.Set(t0.Add(7 * time.Minute))
	fine, _ := s.SeriesFor(ctx, Range1h, []string{"mem"})
	if fine.Interval != "5s" || len(fine.Times) != 13 {
		t.Fatalf("1h: %s, %d points", fine.Interval, len(fine.Times))
	}
	// Pruning: minutes older than 7 days go at the next hourly prune.
	if err := st.SaveHostMinute(ctx, core.HostMinute{Minute: t0.Add(-8 * 24 * time.Hour), Data: []byte(`{"mem.total":[1]}`)}); err != nil {
		t.Fatal(err)
	}
	sample(t0.Add(2 * time.Hour)) // more than an hour after the last prune
	old, _ := st.HostMinutes(ctx, t0.Add(-9*24*time.Hour), t0)
	if len(old) != 0 {
		t.Fatalf("minutes older than 7 days were not pruned: %d", len(old))
	}
	kept, _ := st.HostMinutes(ctx, t0, t0.Add(time.Hour))
	if len(kept) != 6 { // minutes 0-3, 6 and 7 (closed by the last sample)
		t.Fatalf("recent minutes %d, want 6", len(kept))
	}
}

func TestSevenDaysInTenMinutes(t *testing.T) {
	ctx := context.Background()
	st := openStore(t, filepath.Join(t.TempDir(), "ops.db"))
	defer st.Close()
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	clk := &manualClock{now: now}
	s := sampledService(t, st, clk)
	// Minutes of the last 40 minutes, cpu.total = minute index; temp max
	// 50 + index. Minutes 20-29 missing.
	start := now.Add(-40 * time.Minute)
	for i := 0; i < 40; i++ {
		if i >= 20 && i < 30 {
			continue
		}
		data := []byte(`{"cpu.total":[` + itoa(i) + `],"temp{x}":[40,` + itoa(50+i) + `]}`)
		if err := st.SaveHostMinute(ctx, core.HostMinute{Minute: start.Add(time.Duration(i) * time.Minute), Data: data}); err != nil {
			t.Fatal(err)
		}
	}
	res, err := s.SeriesFor(ctx, Range7d, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Interval != "10m" || len(res.Times) != 4 {
		t.Fatalf("7d: %s %v", res.Interval, res.Times)
	}
	var cpu, temp Series
	for _, se := range res.Series {
		switch se.Key {
		case "cpu.total":
			cpu = se
		case "temp{x}":
			temp = se
		}
	}
	// Buckets 0-9 (mean 4.5), 10-19 (14.5), gap, 30-39 (34.5).
	if *cpu.Values[0] != 4.5 || *cpu.Values[1] != 14.5 || cpu.Values[2] != nil || *cpu.Values[3] != 34.5 || cpu.Max != nil {
		t.Fatalf("cpu %v", cpu.Values)
	}
	if *temp.Max[0] != 59 || *temp.Max[3] != 89 || *temp.Values[0] != 40 || temp.Label != "x" || temp.Unit != UnitCelsius {
		t.Fatalf("temp %+v", temp)
	}
}

func TestTopAndCPUMean(t *testing.T) {
	ctx := context.Background()
	dir := copyFixture(t, "owner")
	t0 := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	clk := &manualClock{now: t0}
	s := New(Options{ProcRoot: filepath.Join(dir, "proc"), SysRoot: filepath.Join(dir, "sys"), StatfsFile: filepath.Join(dir, "statfs"),
		Clock: clk, GPUCollectors: []GPUCollector{},
		Units: func() []UnitUsage {
			return []UnitUsage{{Unit: "local/process/a", CPUPercent: 50, RSSBytes: 1 << 30}, {Unit: "local/docker/b", CPUPercent: 10, RSSBytes: 3 << 30},
				{Unit: "local/systemd/c", CPUPercent: 0, RSSBytes: 0}}
		}})
	if _, ok := s.CPUMean(time.Minute); ok {
		t.Fatal("cpu mean without samples")
	}
	s.SampleOnce(ctx)
	bumpOwner(t, dir)
	clk.Set(t0.Add(5 * time.Second))
	s.SampleOnce(ctx)
	if m, ok := s.CPUMean(time.Minute); !ok || !near(m, 40) {
		t.Fatalf("cpu mean %v %v", m, ok)
	}
	top := s.TopUsage(TopCPU, 1)
	// Host: 40% of 4 cores = 160 (percent of one core); units 60.
	if top.Unit != UnitPercent || len(top.Items) != 1 || top.Items[0].Unit != "local/process/a" || !near(*top.Total, 160) || !near(top.Other, 100) {
		t.Fatalf("cpu top %+v", top)
	}
	mem := s.TopUsage(TopMem, 0)
	used := float64((16132604 - 4134492) * 1024)
	if len(mem.Items) != 2 || mem.Items[0].Unit != "local/docker/b" || !near(*mem.Total, used) || !near(mem.Other, used-4*(1<<30)) {
		t.Fatalf("mem top %+v", mem)
	}
	if g := s.TopUsage(TopGPUMem, 0); g.Total != nil || len(g.Items) != 0 || g.Other != 0 {
		t.Fatalf("gpu top without GPU %+v", g)
	}
}
