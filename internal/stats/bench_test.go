package stats

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/store/sqlite"
)

// BenchmarkLongSeries: one unit's 30 days of stored minutes among 40 units'
// worth of rows, aggregated to hours (SPEC-0019 3.3).
// go test ./internal/stats -run '^$' -bench LongSeries -benchtime 20x
func BenchmarkLongSeries(b *testing.B) {
	ctx := context.Background()
	t := &testing.T{}
	st, err := sqlite.Open(ctx, filepath.Join(b.TempDir(), "ops.db"), core.SystemClock{})
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	s, _, id := seriesSampler(t, now)
	s.opts.Store = st
	start := now.Add(-30 * 24 * time.Hour)
	for u := 0; u < 40; u++ {
		name := id.String()
		if u > 0 {
			name = "local/s/other" + string(rune('a'+u%26)) + string(rune('a'+u/26))
		}
		rows := make([]core.UnitMinute, 0, 43200)
		for m := 0; m < 43200; m++ {
			rows = append(rows, core.UnitMinute{Unit: name, Minute: start.Add(time.Duration(m) * time.Minute), CPU: float64(m % 100), CPUMax: 1,
				RSS: 1 << 20, RSSMax: 2 << 20, CPUSeconds: float64(m), Processes: 3})
		}
		if err := st.SaveUnitMinutes(ctx, rows); err != nil {
			b.Fatal(err)
		}
	}
	for _, r := range []Range{Range7d, Range30d} {
		t0 := time.Now()
		pts, _, err := s.LongSeries(ctx, id, r)
		if err != nil {
			b.Fatal(err)
		}
		b.Logf("%s: %v, %d points", r, time.Since(t0), len(pts))
	}
	t0 := time.Now()
	s2, _, _ := seriesSampler(t, now)
	s2.opts.Store = st
	s2.Restore(ctx)
	b.Logf("restore of 40 units (24 h of minutes): %v", time.Since(t0))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := s.LongSeries(ctx, id, Range30d); err != nil {
			b.Fatal(err)
		}
	}
}
