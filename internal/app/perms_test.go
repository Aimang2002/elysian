package app

import (
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// TestRuntimePermissionsTightened (SPEC-0013 B7): a runtime directory at
// 0755 with a database at 0644 is tightened on start (0700, 0600) and the
// change is logged; directories that are not Elysian's (frp/) and files
// reached through symbolic links are left alone; the socket stays usable.
func TestRuntimePermissionsTightened(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { killLeftovers(t, home) })
	writeUnit(t, home, "svc", processUnit(t, true, ""))
	h := start(t, home, "boot-1")
	h.waitStatus("svc", "running", func(s core.Status) bool { return s.Phase == core.PhaseRunning })
	h.stop()

	db := filepath.Join(home, "data", "ops.db")
	frp := filepath.Join(home, "frp")
	outside := filepath.Join(t.TempDir(), "elsewhere.log")
	_ = os.MkdirAll(frp, 0o755)
	_ = os.WriteFile(filepath.Join(frp, "frpc.toml"), nil, 0o644)
	_ = os.WriteFile(outside, nil, 0o644)
	_ = os.Symlink(outside, filepath.Join(home, "logs", "link.log"))
	for p, m := range map[string]fs.FileMode{home: 0o755, db: 0o644, filepath.Join(home, "units.d"): 0o755,
		filepath.Join(home, "units.d", "svc.yaml"): 0o644, filepath.Join(home, "logs"): 0o755, filepath.Join(home, "logs", "svc.log"): 0o644} {
		if err := os.Chmod(p, m); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(home, "config.yaml"), []byte("log_level: info\n"), 0o644)
	_ = os.WriteFile(filepath.Join(home, "secrets.yaml"), []byte("x: y\n"), 0o640)

	logs := &syncBuffer{}
	h = startOpts(t, home, "boot-1", time.Second, 3*time.Second, false, nil, func(o *Options) {
		o.Logger = newTextLogger(logs)
	})
	for p, want := range map[string]fs.FileMode{home: 0o700, db: 0o600, filepath.Join(home, "units.d"): 0o700,
		filepath.Join(home, "units.d", "svc.yaml"): 0o600, filepath.Join(home, "logs"): 0o700, filepath.Join(home, "logs", "svc.log"): 0o600,
		filepath.Join(home, "config.yaml"): 0o600, filepath.Join(home, "secrets.yaml"): 0o600,
		frp: 0o755, filepath.Join(frp, "frpc.toml"): 0o644, outside: 0o644} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s: %v, want %v", p, fi.Mode().Perm(), want)
		}
	}
	out := logs.String()
	if !strings.Contains(out, "path="+db+" from=-rw-r--r-- to=-rw-------") || !strings.Contains(out, "path="+home+" from=-rwxr-xr-x to=-rwx------") {
		t.Fatalf("log:\n%s", out)
	}
	// The managed process still runs and keeps writing its log; the next
	// start (the same boot) adopts it.
	h.waitStatus("svc", "running", func(s core.Status) bool { return s.Phase == core.PhaseRunning })
}

func newTextLogger(w io.Writer) *slog.Logger { return slog.New(slog.NewTextHandler(w, nil)) }
