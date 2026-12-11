// Package deploy holds deployment files; this test checks deploy/install.sh
// against temporary directories only.
package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type installEnv struct {
	t    *testing.T
	bin  string // fake binaries on PATH that record forbidden calls
	log  string
	home string
}

func newInstallEnv(t *testing.T) *installEnv {
	t.Helper()
	root := t.TempDir()
	e := &installEnv{t: t, bin: filepath.Join(root, "fakebin"), log: filepath.Join(root, "calls.log"), home: filepath.Join(root, "home")}
	_ = os.MkdirAll(e.bin, 0o755)
	_ = os.MkdirAll(e.home, 0o755)
	// Any attempt to manage services or processes is recorded.
	for _, name := range []string{"systemctl", "crontab", "kill", "pkill", "killall", "sudo"} {
		script := "#!/bin/sh\necho \"" + name + " $*\" >> " + e.log + "\n"
		if err := os.WriteFile(filepath.Join(e.bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// binary writes a fake elysian binary that answers "version".
func (e *installEnv) binary(version string) string {
	p := filepath.Join(e.t.TempDir(), "elysian")
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho elysian "+version+"\n"), 0o755); err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *installEnv) run(src, dest string) (string, error) {
	cmd := exec.Command("bash", "install.sh", src, dest)
	cmd.Env = []string{"PATH=" + e.bin + ":/usr/bin:/bin", "HOME=" + e.home}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestInstallRefusals(t *testing.T) {
	e := newInstallEnv(t)
	bin := e.binary("v1")
	old := t.TempDir()
	_ = os.WriteFile(filepath.Join(old, "manager.py"), []byte("# old manager"), 0o644)
	_ = os.WriteFile(filepath.Join(old, "elysian"), []byte("old"), 0o755)
	link := filepath.Join(t.TempDir(), "link")
	_ = os.Symlink(old, link)
	cases := []struct{ name, src, dest, want string }{
		{"no destination", bin, "", "no default"},
		{"relative destination", bin, "rel/dir", "absolute"},
		{"missing destination", bin, filepath.Join(t.TempDir(), "nope"), "does not exist"},
		{"old manager directory", bin, old, "manager.py"},
		{"old manager through a symlink", bin, link, "manager.py"},
		{"home directory", bin, e.home, "refusing"},
		{"no binary", filepath.Join(t.TempDir(), "missing"), t.TempDir(), "make build"},
	}
	for _, c := range cases {
		out, err := e.run(c.src, c.dest)
		if err == nil || !strings.Contains(out, c.want) {
			t.Errorf("%s: err=%v out=%q", c.name, err, out)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(old, "elysian")); string(b) != "old" {
		t.Fatal("the old manager's directory was modified")
	}
	if entries, _ := os.ReadDir(old); len(entries) != 2 {
		t.Fatalf("files were added to the old manager's directory: %v", entries)
	}
	if b, err := os.ReadFile(e.log); err == nil && len(b) > 0 {
		t.Fatalf("install called service or process tools: %s", b)
	}
}

func TestInstallKeepsPreviousVersion(t *testing.T) {
	e := newInstallEnv(t)
	dest := t.TempDir()
	if out, err := e.run(e.binary("v1"), dest); err != nil {
		t.Fatalf("first install: %v %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dest, "elysian.prev")); err == nil {
		t.Fatal("elysian.prev after the first install")
	}
	out, err := e.run(e.binary("v2"), dest)
	if err != nil {
		t.Fatalf("second install: %v %s", err, out)
	}
	cur, _ := exec.Command(filepath.Join(dest, "elysian")).Output()
	prev, _ := exec.Command(filepath.Join(dest, "elysian.prev")).Output()
	if strings.TrimSpace(string(cur)) != "elysian v2" || strings.TrimSpace(string(prev)) != "elysian v1" {
		t.Fatalf("current %q previous %q", cur, prev)
	}
	entries, _ := os.ReadDir(dest)
	for _, en := range entries {
		if strings.HasPrefix(en.Name(), ".") {
			t.Fatalf("temporary file left behind: %s", en.Name())
		}
	}
	if b, err := os.ReadFile(e.log); err == nil && len(b) > 0 {
		t.Fatalf("install called service or process tools: %s", b)
	}
	if !strings.Contains(out, "nothing was started or stopped") {
		t.Fatalf("output %q", out)
	}
}

func TestServiceTemplate(t *testing.T) {
	b, err := os.ReadFile("elysian.service")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		"KillMode=process", "Restart=always", "RestartSec=3", "WantedBy=default.target",
		"Environment=ELYSIAN_HOME=%h/Elysian", "WorkingDirectory=%h/Elysian", "ExecStart=%h/Elysian/elysian serve\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("elysian.service lacks %q", want)
		}
	}
	if strings.Contains(s, "--dev") {
		t.Error("the production unit must never pass --dev")
	}
}
