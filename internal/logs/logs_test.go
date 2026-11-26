package logs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

func readAll(t *testing.T, s core.LogStream) []string {
	t.Helper()
	var out []string
	for {
		l, err := s.Next(context.Background())
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, l.Text)
	}
}

func TestTail(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.log")
	var b strings.Builder
	for i := 1; i <= 5000; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	_ = os.WriteFile(p, []byte(b.String()), 0o644)
	src := NewFileSource(core.SystemClock{}, 10*time.Millisecond)
	cases := []struct {
		tail  int
		first string
		n     int
	}{{3, "line 4998", 3}, {1, "line 5000", 1}, {10000, "line 1", 5000}}
	for _, c := range cases {
		s, err := src.Open(context.Background(), p, core.LogQuery{Tail: c.tail})
		if err != nil {
			t.Fatal(err)
		}
		lines := readAll(t, s)
		if len(lines) != c.n || lines[0] != c.first || lines[len(lines)-1] != "line 5000" {
			t.Errorf("tail %d: got %d lines, first %q", c.tail, len(lines), lines[0])
		}
		_ = s.Close()
	}
	// Missing file: empty stream.
	s, _ := src.Open(context.Background(), filepath.Join(dir, "none.log"), core.LogQuery{Tail: 5})
	if lines := readAll(t, s); len(lines) != 0 {
		t.Fatalf("missing file lines %v", lines)
	}
}

type follower struct {
	t     *testing.T
	lines chan string
}

func follow(t *testing.T, ctx context.Context, path string) *follower {
	src := NewFileSource(core.SystemClock{}, 10*time.Millisecond)
	s, err := src.Open(ctx, path, core.LogQuery{Tail: 1, Follow: true})
	if err != nil {
		t.Fatal(err)
	}
	f := &follower{t: t, lines: make(chan string, 1000)}
	go func() {
		defer s.Close()
		for {
			l, err := s.Next(ctx)
			if err != nil {
				return
			}
			f.lines <- l.Text
		}
	}()
	return f
}

func (f *follower) expect(want ...string) {
	f.t.Helper()
	for _, w := range want {
		select {
		case got := <-f.lines:
			if got != w {
				f.t.Fatalf("got %q, want %q", got, w)
			}
		case <-time.After(3 * time.Second):
			f.t.Fatalf("timed out waiting for %q", w)
		}
	}
}

func appendLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		t.Fatal(err)
	}
}

func TestFollowAcrossCopyTruncateRotation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := filepath.Join(t.TempDir(), "svc.log")
	// A writer that keeps one O_APPEND descriptor, like a supervised process.
	w, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	fmt.Fprintln(w, "old")
	f := follow(t, ctx, p)
	f.expect("old")
	fmt.Fprintln(w, "before rotation 1")
	fmt.Fprintln(w, "before rotation 2")
	rotated, err := RotateIfLarger(p, 1, 3)
	if err != nil || !rotated {
		t.Fatalf("rotate %v %v", rotated, err)
	}
	fmt.Fprintln(w, "after rotation")
	f.expect("before rotation 1", "before rotation 2", "after rotation")
	fi, _ := os.Stat(p)
	if fi.Size() != int64(len("after rotation\n")) {
		t.Fatalf("writer did not continue at the new end: size %d", fi.Size())
	}
	if b, _ := os.ReadFile(p + ".1"); !strings.Contains(string(b), "before rotation 2") {
		t.Fatalf("copy content %q", b)
	}
}

func TestFollowAcrossRenameRotation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := filepath.Join(t.TempDir(), "svc.log")
	appendLine(t, p, "first")
	f := follow(t, ctx, p)
	f.expect("first")
	appendLine(t, p, "second")
	if err := os.Rename(p, p+".1"); err != nil {
		t.Fatal(err)
	}
	appendLine(t, p, "third")
	f.expect("second", "third")
}

func TestFollowWaitsForMissingFile(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := filepath.Join(t.TempDir(), "later.log")
	f := follow(t, ctx, p)
	appendLine(t, p, "hello")
	f.expect("hello")
}

func TestRotateKeepsN(t *testing.T) {
	p := filepath.Join(t.TempDir(), "r.log")
	for i := 1; i <= 5; i++ {
		_ = os.WriteFile(p, []byte(fmt.Sprintf("gen %d\n", i)), 0o644)
		if ok, err := RotateIfLarger(p, 1, 3); err != nil || !ok {
			t.Fatalf("rotate %d: %v %v", i, ok, err)
		}
	}
	for i, want := range map[int]string{1: "gen 5\n", 2: "gen 4\n", 3: "gen 3\n"} {
		b, err := os.ReadFile(fmt.Sprintf("%s.%d", p, i))
		if err != nil || string(b) != want {
			t.Errorf(".%d = %q %v", i, b, err)
		}
	}
	if _, err := os.Stat(p + ".4"); !os.IsNotExist(err) {
		t.Errorf(".4 exists")
	}
	if ok, _ := RotateIfLarger(p, 1<<20, 3); ok {
		t.Error("rotated a small file")
	}
}

func TestRotateCopiesBytesAppendedDuringTheCopy(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.log")
	if err := os.WriteFile(path, []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n, err := copyFile(path, path+".1")
	if err != nil || n != 8 {
		t.Fatalf("copy %d %v", n, err)
	}
	// A write lands after the copy and before the truncation.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("three\n")
	_ = f.Close()
	if err := catchUp(path, path+".1", n); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path + ".1"); string(b) != "one\ntwo\nthree\n" {
		t.Fatalf("copy holds %q", b)
	}
}
