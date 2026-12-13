package host

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/store/sqlite"
)

// BenchmarkLongRanges measures SPEC-0019 at the 30-day scale: 43 200
// stored minutes of 54 series (about 1.5 KB each, like the panel's).
// go test ./internal/host -run '^$' -bench LongRanges -benchtime 20x
func BenchmarkLongRanges(b *testing.B) {
	ctx := context.Background()
	st := openStoreB(b, filepath.Join(b.TempDir(), "ops.db"))
	defer st.Close()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	start := now.Add(-30 * 24 * time.Hour)
	keys := []string{"cpu.total", "cpu.user", "cpu.system", "cpu.iowait", "load.1", "load.5", "load.15", "mem.total", "mem.used",
		"mem.cached", "mem.available", "swap.total", "swap.used", "mem.pressure"}
	for i := 0; i < 4; i++ {
		keys = append(keys, fmt.Sprintf("cpu.core{%d}", i))
	}
	for _, d := range []string{"/", "/boot/efi", "/mnt/data", "/mnt/x"} {
		keys = append(keys, "disk.used{"+d+"}", "disk.total{"+d+"}")
	}
	for _, d := range []string{"nvme0n1", "nvme1n1", "sda"} {
		keys = append(keys, "diskio.read{"+d+"}", "diskio.write{"+d+"}", "diskio.busy{"+d+"}")
	}
	for _, n := range []string{"enp2s0f1", "docker0", "wlp3s0"} {
		keys = append(keys, "net.rx{"+n+"}", "net.tx{"+n+"}")
	}
	keys = append(keys, "temp{coretemp}", "temp{acpitz}", "temp{nvme}", "power.ac", "battery.capacity{BAT0}", "gpu.util{nvidia0}")
	t0 := time.Now()
	for m := 0; m < 30*24*60; m++ {
		row := map[string][]float64{}
		for i, k := range keys {
			v := float64((m*7+i*13)%1000) + 0.37
			if i%3 == 0 {
				row[k] = []float64{v, v + 11.11}
			} else {
				row[k] = []float64{v}
			}
		}
		data, _ := json.Marshal(row)
		if err := st.SaveHostMinute(ctx, core.HostMinute{Minute: start.Add(time.Duration(m) * time.Minute), Data: data}); err != nil {
			b.Fatal(err)
		}
	}
	b.Logf("setup: %d keys, %v to write 43200 minutes", len(keys), time.Since(t0))
	clk := &manualClock{now: now}
	s := New(Options{Store: st, Clock: clk, GPUCollectors: []GPUCollector{}})
	t0 = time.Now()
	s.initHistory(ctx)
	b.Logf("first start (catch-up of 30 days): %v", time.Since(t0))
	t0 = time.Now()
	s2 := New(Options{Store: st, Clock: clk, GPUCollectors: []GPUCollector{}})
	s2.initHistory(ctx)
	b.Logf("later start (load aggregates, seed hour): %v", time.Since(t0))
	for _, r := range []Range{Range7d, Range30d} {
		clear(s.cache)
		t0 = time.Now()
		body, _, err := s.SeriesJSON(ctx, r, nil)
		if err != nil {
			b.Fatal(err)
		}
		b.Logf("%s uncached: %v, %d KB", r, time.Since(t0), len(body)/1024)
		t0 = time.Now()
		_, _, _ = s.SeriesJSON(ctx, r, nil)
		b.Logf("%s cached: %v", r, time.Since(t0))
	}
	t0 = time.Now()
	res, _ := s.SeriesFor(ctx, Range24h, nil)
	b.Logf("24h (minutes from the store): %v, %d points", time.Since(t0), len(res.Times))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		clear(s.cache)
		if _, _, err := s.SeriesJSON(ctx, Range7d, nil); err != nil {
			b.Fatal(err)
		}
	}
}

func openStoreB(b *testing.B, path string) *sqlite.Store {
	b.Helper()
	st, err := sqlite.Open(context.Background(), path, core.SystemClock{})
	if err != nil {
		b.Fatal(err)
	}
	return st
}
