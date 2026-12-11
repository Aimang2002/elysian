package diskguard

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aimang2002/elysian/internal/core"
)

func TestLevel(t *testing.T) {
	const gib = 1 << 30
	for _, c := range []struct {
		avail, total uint64
		want         core.StorageLevel
	}{
		{50 * gib, 100 * gib, core.StorageOK},
		{2 * gib, 20 * gib, core.StorageOK},          // 10%
		{4 * gib, 100 * gib, core.StorageLow},        // under 5%
		{gib - 1, 8 * gib, core.StorageLow},          // under 1 GiB
		{256<<20 - 1, 8 * gib, core.StorageCritical}, // under 256 MiB
		{0, 0, core.StorageCritical},
	} {
		if got := Level(c.avail, c.total); got != c.want {
			t.Errorf("Level(%d, %d) = %v, want %v", c.avail, c.total, got, c.want)
		}
	}
}

// TestGuardTransitions: a change of level is logged once; a failed
// measurement keeps the last level and is logged once.
func TestGuardTransitions(t *testing.T) {
	var buf bytes.Buffer
	avail, total := uint64(50<<30), uint64(100<<30)
	var fail error
	g := New(Options{Path: "/data", Logger: slog.New(slog.NewTextHandler(&buf, nil)),
		Statfs: func(string) (uint64, uint64, error) { return avail, total, fail }})
	if st := g.StorageStatus(); st.Level != core.StorageOK || !st.Known || st.AvailableBytes != avail {
		t.Fatalf("initial %+v", st)
	}
	avail = 500 << 20
	g.Check()
	g.Check()
	avail = 100 << 20
	g.Check()
	fail = errors.New("boom")
	g.Check()
	g.Check()
	if g.StorageStatus().Level != core.StorageCritical {
		t.Fatal("a failed measurement changed the level")
	}
	fail, avail = nil, 50<<30
	g.Check()
	out := buf.String()
	for want, n := range map[string]int{"data disk low": 1, "data disk almost full": 1, "cannot measure": 1, "has room again": 1} {
		if c := strings.Count(out, want); c != n {
			t.Errorf("%q logged %d times, want %d:\n%s", want, c, n, out)
		}
	}
}

func TestFixtureStatfs(t *testing.T) {
	f := filepath.Join(t.TempDir(), "statfs")
	_ = os.WriteFile(f, []byte("# mount total used avail\n/ 100 90 10\n/home 1000 900 100\n/home/x/data 50 49 1\n"), 0o600)
	fs := FixtureStatfs(f)
	for path, want := range map[string]uint64{"/home/x/data": 1, "/home/x/data/sub": 1, "/home/y": 100, "/var": 10, "/home/x/database": 100} {
		if a, _, err := fs(path); err != nil || a != want {
			t.Errorf("%s: %d %v, want %d", path, a, err, want)
		}
	}
}
