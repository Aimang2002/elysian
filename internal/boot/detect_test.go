package boot

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/events"
	"github.com/Aimang2002/elysian/internal/store/sqlite"
)

// TestDetectSurvivesWriteFailures (SPEC-0013 A5): a new boot is detected
// even when the database refuses writes (a full disk); the panel starts.
func TestDetectSurvivesWriteFailures(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "ops.db"), core.SystemClock{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetQueryOnly(ctx, true); err != nil {
		t.Fatal(err)
	}
	tr := New(Options{Store: st, Intents: st, Bus: events.NewBus(core.SystemClock{}, 0, nil), Clock: core.SystemClock{},
		BootID: func() (string, error) { return "boot-x", nil }})
	s, isNew, err := tr.Detect(ctx)
	if err != nil || !isNew || s.ID != "boot-x" {
		t.Fatalf("Detect = %+v, %v, %v", s, isNew, err)
	}
}
