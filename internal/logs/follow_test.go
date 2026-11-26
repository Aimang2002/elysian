package logs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// These tests drive the follower synchronously and place rotations at
// exact points through its hooks, so each interleaving happens every run.

type syncFollower struct {
	t  *testing.T
	st *fileStream
	w  *os.File
	p  string
}

func newSyncFollower(t *testing.T, initial string, q core.LogQuery) *syncFollower {
	t.Helper()
	p := filepath.Join(t.TempDir(), "svc.log")
	// One O_APPEND descriptor, like a supervised process.
	w, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	fmt.Fprint(w, initial)
	q.Follow = true
	s, err := NewFileSource(core.SystemClock{}, time.Millisecond).Open(context.Background(), p, q)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return &syncFollower{t: t, st: s.(*fileStream), w: w, p: p}
}

func (f *syncFollower) write(s string) { fmt.Fprint(f.w, s) }

func (f *syncFollower) rotate(keep int) {
	f.t.Helper()
	if ok, err := RotateIfLarger(f.p, 1, keep); err != nil || !ok {
		f.t.Fatalf("rotate %v %v", ok, err)
	}
}

// expect reads lines synchronously; "<gap>" stands for a gap marker.
func (f *syncFollower) expect(want ...string) {
	f.t.Helper()
	for _, w := range want {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		l, err := f.st.Next(ctx)
		cancel()
		got := l.Text
		if l.Gap {
			got = "<gap>"
		}
		if err != nil || got != w {
			f.t.Fatalf("got %q (%v), want %q", got, err, w)
		}
	}
}

func (f *syncFollower) expectNothing() {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if l, err := f.st.Next(ctx); err == nil {
		f.t.Fatalf("unexpected line %+v", l)
	}
}

func TestFollowTruncateAndRegrowBeforeLooking(t *testing.T) {
	f := newSyncFollower(t, "old\n", core.LogQuery{Tail: 1})
	f.expect("old")
	f.write("before rotation 1\nbefore rotation 2\n")
	f.rotate(3)
	f.write("after rotation\n") // the live file grows past our old offset
	f.expect("before rotation 1", "before rotation 2", "after rotation")
	f.expectNothing()
}

func TestFollowTruncateWithoutRegrow(t *testing.T) {
	f := newSyncFollower(t, "old\n", core.LogQuery{Tail: 1})
	f.expect("old")
	f.write("before rotation 1\nbefore rotation 2\n")
	f.rotate(3)
	f.expect("before rotation 1", "before rotation 2")
	f.write("after rotation\n")
	f.expect("after rotation")
}

func TestFollowRotationBetweenCheckAndRead(t *testing.T) {
	f := newSyncFollower(t, "old\n", core.LogQuery{Tail: 1})
	f.expect("old")
	f.write("before rotation 1\nbefore rotation 2\n")
	done := false
	f.st.hook = func(point string) {
		if point == "before-read" && !done {
			done = true
			f.rotate(3)
			f.write("after rotation\n")
		}
	}
	f.expect("before rotation 1", "before rotation 2", "after rotation")
}

func TestFollowTornReadIsNotTrusted(t *testing.T) {
	f := newSyncFollower(t, "old\n", core.LogQuery{Tail: 1})
	f.expect("old")
	f.write("before rotation 1\nbefore rotation 2\n")
	f.rotate(3)
	f.write("after rotation\n")
	// The kernel may return the old first bytes stitched to the new ones
	// when a read races the truncate and the rewrite; inject exactly that.
	torn := true
	f.st.readAt = func(b []byte, off int64) (int, error) {
		if torn && off == 0 && len(b) > sigLen { // a data read, not a fingerprint check
			torn = false
			return copy(b, "old\nr rotation\n"), nil
		}
		return f.st.f.ReadAt(b, off)
	}
	f.expect("before rotation 1", "before rotation 2", "after rotation")
}

func TestFollowUnrecoverableRotationEmitsGap(t *testing.T) {
	f := newSyncFollower(t, "old\n", core.LogQuery{Tail: 1})
	f.expect("old")
	f.write("lost 1\nlost 2\npartial")
	f.rotate(0) // no copy is kept: the unread lines cannot be recovered
	f.write("after rotation\n")
	f.expect("<gap>", "after rotation")
	f.expectNothing()
}

func TestFollowFromEndStartsAtALineBoundary(t *testing.T) {
	f := newSyncFollower(t, "a\nbc", core.LogQuery{})
	f.write("d\n")
	f.expect("bcd") // never the fragment "d"
}

func TestFollowRenameRightAfterAnEmptyRead(t *testing.T) {
	f := newSyncFollower(t, "first\n", core.LogQuery{Tail: 1})
	f.expect("first")
	done := false
	f.st.hook = func(point string) {
		// The follower just found nothing new; before it checks for a
		// rotation, a line lands in the old file, the file is renamed and
		// the new one gets a line.
		if point == "before-rotation-check" && !done {
			done = true
			f.write("second\n")
			if err := os.Rename(f.p, f.p+".1"); err != nil {
				t.Fatal(err)
			}
			nf, err := os.OpenFile(f.p, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprint(nf, "third\n")
			nf.Close()
		}
	}
	f.expect("second", "third")
}
