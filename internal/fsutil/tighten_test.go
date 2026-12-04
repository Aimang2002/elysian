package fsutil

import (
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func perm(t *testing.T, p string) fs.FileMode {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// TestTighten: group and other bits go, owner bits stay; symbolic links
// are not followed; other owners' files and missing paths are skipped.
func TestTighten(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "logs")
	_ = os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	_ = os.Chmod(dir, 0o755)
	_ = os.Chmod(filepath.Join(dir, "sub"), 0o750)
	_ = os.WriteFile(filepath.Join(dir, "a.log"), nil, 0o644)
	_ = os.WriteFile(filepath.Join(dir, "sub", "run.sh"), nil, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "ok.log"), nil, 0o600)
	outside := filepath.Join(root, "outside.txt")
	_ = os.WriteFile(outside, nil, 0o644)
	_ = os.Symlink(outside, filepath.Join(dir, "link"))
	ln, err := net.Listen("unix", filepath.Join(dir, "s.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_ = os.Chmod(filepath.Join(dir, "s.sock"), 0o666)

	done, errs := Tighten(dir, true, os.Getuid())
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	for p, want := range map[string]fs.FileMode{dir: 0o700, filepath.Join(dir, "sub"): 0o700, filepath.Join(dir, "a.log"): 0o600,
		filepath.Join(dir, "sub", "run.sh"): 0o700, filepath.Join(dir, "ok.log"): 0o600, filepath.Join(dir, "s.sock"): 0o600, outside: 0o644} {
		if got := perm(t, p); got != want {
			t.Errorf("%s: %v, want %v", p, got, want)
		}
	}
	if len(done) != 5 {
		t.Fatalf("changes %+v", done)
	}
	// A second pass changes nothing; a missing path is no error.
	if done, errs := Tighten(dir, true, os.Getuid()); len(done) != 0 || len(errs) != 0 {
		t.Fatalf("second pass: %+v %v", done, errs)
	}
	if done, errs := Tighten(filepath.Join(root, "nope"), true, os.Getuid()); len(done) != 0 || len(errs) != 0 {
		t.Fatal("missing path")
	}
	// Not recursive: only the path itself.
	_ = os.Chmod(dir, 0o755)
	_ = os.Chmod(filepath.Join(dir, "a.log"), 0o644)
	if done, _ := Tighten(dir, false, os.Getuid()); len(done) != 1 || perm(t, filepath.Join(dir, "a.log")) != 0o644 {
		t.Fatalf("non-recursive: %+v", done)
	}
	// Someone else's files are left alone.
	if done, _ := Tighten(filepath.Join(dir, "a.log"), false, os.Getuid()+1); len(done) != 0 {
		t.Fatal("tightened another owner's file")
	}
}
