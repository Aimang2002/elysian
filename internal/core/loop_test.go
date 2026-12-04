package core

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// TestRunLoopRecovers: a loop that panics is logged and runs again after
// the backoff, which doubles; a normal return ends it; ctx ends the wait.
func TestRunLoopRecovers(t *testing.T) {
	buf := &lockedBuffer{}
	l := &Loops{Logger: slog.New(slog.NewTextHandler(buf, nil)), MinBackoff: 10 * time.Millisecond, MaxBackoff: 40 * time.Millisecond}
	ctx := WithLoops(context.Background(), l)
	var runs atomic.Int32
	var at []time.Time
	done := make(chan struct{})
	go func() {
		defer close(done)
		RunLoop(ctx, "test.loop", func(context.Context) {
			at = append(at, time.Now())
			if runs.Add(1) <= 3 {
				var m map[string]int
				m["boom"]++ // a real runtime panic
			}
		})
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not end")
	}
	if runs.Load() != 4 {
		t.Fatalf("runs = %d, want 4", runs.Load())
	}
	if st := l.Stats("test.loop"); st.Runs != 4 || st.Panics != 3 {
		t.Fatalf("stats = %+v", st)
	}
	if gap := at[3].Sub(at[2]); gap < 35*time.Millisecond {
		t.Fatalf("third backoff %s, want about 40ms (doubling, capped)", gap)
	}
	out := buf.String()
	if strings.Count(out, "background loop panicked") != 3 || !strings.Contains(out, "loop=test.loop") ||
		!strings.Contains(out, "assignment to entry in nil map") || !strings.Contains(out, "loop_test.go") {
		t.Fatalf("log:\n%s", out)
	}

	// ctx ends the backoff wait.
	cctx, cancel := context.WithCancel(WithLoops(context.Background(), &Loops{Logger: slog.New(slog.DiscardHandler), MinBackoff: time.Hour}))
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		RunLoop(cctx, "test.wait", func(context.Context) { panic("x") })
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("RunLoop did not end with its context")
	}
}

// TestRunLoopFault: the fault hook runs inside the recovered region.
func TestRunLoopFault(t *testing.T) {
	l := &Loops{Logger: slog.New(slog.DiscardHandler), MinBackoff: time.Millisecond,
		Fault: func(name string, run int) {
			if run == 1 {
				panic("injected")
			}
		}}
	var wg sync.WaitGroup
	var ran atomic.Bool
	GoLoop(WithLoops(context.Background(), l), &wg, "faulty", func(context.Context) { ran.Store(true) })
	wg.Wait()
	if !ran.Load() || l.Stats("faulty") != (LoopStats{Runs: 2, Panics: 1}) {
		t.Fatalf("ran=%v stats=%+v", ran.Load(), l.Stats("faulty"))
	}
}

// TestGuard: one-shot work is not run again; the panic is logged.
func TestGuard(t *testing.T) {
	buf := &lockedBuffer{}
	ctx := WithLoops(context.Background(), &Loops{Logger: slog.New(slog.NewTextHandler(buf, nil))})
	n := 0
	if !Guard(ctx, "task", func(context.Context) { n++; panic("bad") }) || n != 1 {
		t.Fatalf("Guard: n=%d", n)
	}
	if Guard(ctx, "task", func(context.Context) {}) {
		t.Fatal("Guard reported a panic for a normal return")
	}
	if !strings.Contains(buf.String(), "task=task") {
		t.Fatalf("log: %s", buf.String())
	}
	// Without a supervisor in the context it still recovers.
	if !Guard(context.Background(), "bare", func(context.Context) { panic("bad") }) {
		t.Fatal("no recovery without a supervisor")
	}
}
