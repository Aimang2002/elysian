package stats

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/store/sqlite"
)

func storedSampler(t *testing.T, st core.UnitMetricsStore, now time.Time) (*Sampler, *fixedClock, core.UnitID) {
	t.Helper()
	s, clk, id := seriesSampler(t, now)
	s.opts.Store, s.opts.Retention = st, 30*24*time.Hour
	return s, clk, id
}

func openStats(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "ops.db"), core.SystemClock{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// addStored adds a sample through the buffers that write to the store.
func (s *Sampler) addStored(id core.UnitID, st core.Stats) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.ring[id]
	if !ok {
		u = s.newSeries(id)
		s.ring[id] = u
	}
	u.add(st)
}

func TestMinutesStoredRestoredAndAggregated(t *testing.T) {
	ctx := context.Background()
	st := openStats(t)
	base := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	s, clk, id := storedSampler(t, st, base)
	// Minute 0: cpu 10 and 30, rss 100 and 300; minute 1: one sample.
	s.addStored(id, core.Stats{Time: base.Add(5 * time.Second), CPUSeconds: 1, CPUPercent: 10, RSSBytes: 100, Processes: 1})
	s.addStored(id, core.Stats{Time: base.Add(35 * time.Second), CPUSeconds: 2, CPUPercent: 30, RSSBytes: 300, Processes: 2})
	s.addStored(id, core.Stats{Time: base.Add(65 * time.Second), CPUSeconds: 3, CPUPercent: 50, RSSBytes: 500, Processes: 2})
	s.persist(ctx, base.Add(70*time.Second)) // minute 0 is over
	rows, _ := st.UnitMinutes(ctx, id.String(), base, base.Add(time.Hour))
	if len(rows) != 1 {
		t.Fatalf("stored minutes %+v", rows)
	}
	if m := rows[0]; m.CPU != 20 || m.CPUMax != 30 || m.RSS != 200 || m.RSSMax != 300 || m.CPUSeconds != 2 || m.Processes != 2 {
		t.Fatalf("minute 0 %+v", m)
	}
	// Shutdown writes the minute in progress.
	clk.now = base.Add(80 * time.Second)
	s.flushAll()
	if rows, _ = st.UnitMinutes(ctx, id.String(), base, base.Add(time.Hour)); len(rows) != 2 {
		t.Fatalf("after shutdown %d minutes", len(rows))
	}

	// A new sampler (restart) fills its buffers from the store.
	s2, _, _ := storedSampler(t, st, base.Add(2*time.Minute+10*time.Second))
	s2.Restore(ctx)
	if pts, _ := s2.Series(id, Range6h, false); len(pts) != 2 || pts[0].CPUPercent != 20 || pts[0].RSSBytes != 300 {
		t.Fatalf("6h after restart: %+v", pts)
	}
	pts, step := s2.Series(id, Range1h, false)
	if len(pts) != 2 || step != 10*time.Second {
		t.Fatalf("1h after restart is the seed: %+v", pts)
	}
	if until := s2.SeededUntil(id, Range1h); !until.Equal(base.Add(time.Minute)) {
		t.Fatalf("seeded until %v", until)
	}
	if len(s2.Latest(time.Hour)) != 0 {
		t.Fatal("the seed must never be the latest sample")
	}
	if sp := s2.SparklinesAt(base.Add(2 * time.Minute)); sp[id] == nil {
		t.Fatal("sparkline after restart must show the seed")
	}
	// A fine sample after the restart: the seed stays before it.
	s2.addStored(id, core.Stats{Time: base.Add(2*time.Minute + 5*time.Second), CPUPercent: 7})
	if pts, _ = s2.Series(id, Range1h, false); len(pts) != 3 || pts[2].CPUPercent != 7 {
		t.Fatalf("seed then samples: %+v", pts)
	}
}

func TestLongSeriesBuckets(t *testing.T) {
	ctx := context.Background()
	st := openStats(t)
	now := time.Date(2026, 12, 14, 12, 25, 0, 0, time.UTC)
	s, _, id := storedSampler(t, st, now)
	// Minutes 11:50-12:24: cpu = minute index, rss_max = 100 x index.
	start := now.Add(-35 * time.Minute)
	var rows []core.UnitMinute
	for i := 0; i < 35; i++ {
		rows = append(rows, core.UnitMinute{Unit: id.String(), Minute: start.Add(time.Duration(i) * time.Minute),
			CPU: float64(i), CPUMax: float64(i), RSS: 1, RSSMax: uint64(100 * i), CPUSeconds: float64(i), Processes: 1})
	}
	if err := st.SaveUnitMinutes(ctx, rows); err != nil {
		t.Fatal(err)
	}
	pts, end, err := s.LongSeries(ctx, id, Range7d)
	if err != nil {
		t.Fatal(err)
	}
	// Buckets 11:50, 12:00, 12:10; 12:20 is in progress and left out.
	if !end.Equal(now.Truncate(10*time.Minute)) || len(pts) != 3 {
		t.Fatalf("7d: end %v, %d points", end, len(pts))
	}
	if pts[0].CPUPercent != 4.5 || pts[0].RSSBytes != 900 || pts[2].CPUSeconds != 29 {
		t.Fatalf("buckets %+v", pts)
	}
	if pts, _, _ := s.LongSeries(ctx, id, Range30d); len(pts) != 1 || pts[0].CPUPercent != 4.5 {
		t.Fatalf("30d: %+v", pts) // only 11:00-11:59 is a closed hour: minutes 11:50-11:59
	}
	if _, ok := ParseRange("30d"); !ok {
		t.Fatal("30d must parse")
	}
}
