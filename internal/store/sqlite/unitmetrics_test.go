package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

func TestUnitMinutesAndHostRollups(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	t0 := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	rows := []core.UnitMinute{
		{Unit: "local/process/a", Minute: t0, CPU: 1.5, CPUMax: 3, RSS: 10, RSSMax: 20, CPUSeconds: 7, Processes: 2},
		{Unit: "local/process/a", Minute: t0.Add(time.Minute), CPU: 2, CPUMax: 2, RSS: 11, RSSMax: 11, CPUSeconds: 8, Processes: 2},
		{Unit: "local/process/b", Minute: t0, CPU: 5, CPUMax: 5, RSS: 1, RSSMax: 1, Processes: 1},
	}
	if err := s.SaveUnitMinutes(ctx, rows); err != nil {
		t.Fatal(err)
	}
	// A minute written again replaces the row.
	rows[0].CPU = 1.75
	if err := s.SaveUnitMinutes(ctx, rows[:1]); err != nil {
		t.Fatal(err)
	}
	a, _ := s.UnitMinutes(ctx, "local/process/a", t0, t0.Add(time.Hour))
	if len(a) != 2 || a[0].CPU != 1.75 || a[0].RSSMax != 20 || a[1].Minute != t0.Add(time.Minute) {
		t.Fatalf("unit a %+v", a)
	}
	if all, _ := s.AllUnitMinutes(ctx, t0, t0.Add(time.Hour)); len(all) != 3 || all[2].Unit != "local/process/b" {
		t.Fatalf("all %+v", all)
	}
	// Buckets aggregated in SQLite: one 10-minute bucket of unit a, with the
	// last minute's cpu_seconds.
	bk, err := s.UnitBuckets(ctx, "local/process/a", 10*time.Minute, t0, t0.Add(time.Hour))
	if err != nil || len(bk) != 1 || bk[0].CPU != 1.875 || bk[0].CPUMax != 3 || bk[0].RSSMax != 20 || bk[0].CPUSeconds != 8 || !bk[0].Minute.Equal(t0) {
		t.Fatalf("buckets %+v %v", bk, err)
	}
	if n, _ := s.PruneUnitMinutes(ctx, t0.Add(time.Minute)); n != 2 {
		t.Fatalf("pruned %d", n)
	}

	if _, ok, _ := s.LastHostRollup(ctx, 10*time.Minute); ok {
		t.Fatal("no aggregate yet")
	}
	agg := []core.HostMinute{{Minute: t0, Data: []byte(`{"cpu.total":[1]}`)}, {Minute: t0.Add(10 * time.Minute), Data: []byte(`{"cpu.total":[2]}`)}}
	if err := s.SaveHostRollups(ctx, 10*time.Minute, agg); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveHostRollups(ctx, time.Hour, agg[:1]); err != nil {
		t.Fatal(err)
	}
	got, _ := s.HostRollups(ctx, 10*time.Minute, t0, t0.Add(time.Hour))
	if len(got) != 2 || string(got[1].Data) != `{"cpu.total":[2]}` {
		t.Fatalf("10m %+v", got)
	}
	if last, ok, _ := s.LastHostRollup(ctx, 10*time.Minute); !ok || !last.Equal(t0.Add(10*time.Minute)) {
		t.Fatalf("last %v %v", last, ok)
	}
	if n, _ := s.PruneHostRollups(ctx, t0.Add(time.Minute)); n != 2 { // the 10-minute and the hourly bucket at t0
		t.Fatalf("pruned aggregates %d", n)
	}
}
