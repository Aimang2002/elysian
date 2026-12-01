package policy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// keep is how long usage is remembered: the budget window is an hour and
// a cooldown at most 24h.
const keep = 24 * time.Hour

// Ledger counts the changes charged to statements (budgets) and the last
// change of each unit (cooldowns), per principal. It keeps the last 24
// hours in memory and writes every record through to the store, so a
// restart of the panel keeps budgets and cooldowns.
type Ledger struct {
	store core.UsageStore
	clock core.Clock

	mu   sync.Mutex
	recs []core.UsageRecord // oldest first
	adds int
}

// NewLedger loads the last 24 hours from store (nil: memory only).
func NewLedger(ctx context.Context, store core.UsageStore, clock core.Clock) (*Ledger, error) {
	if clock == nil {
		clock = core.SystemClock{}
	}
	l := &Ledger{store: store, clock: clock}
	if store != nil {
		recs, err := store.ListUsage(ctx, clock.Now().Add(-keep))
		if err != nil {
			return nil, fmt.Errorf("load policy usage: %w", err)
		}
		l.recs = recs
	}
	return l, nil
}

// StatementKey identifies a statement of a principal across restarts: its
// index and a hash of its content, so a changed statement starts afresh.
func StatementKey(i int, s core.Statement) string {
	b, _ := json.Marshal(s)
	sum := sha256.Sum256(b)
	return fmt.Sprintf("%d:%s", i, hex.EncodeToString(sum[:6]))
}

// used counts the changes charged to a statement since a time and returns
// the oldest of them.
func (l *Ledger) used(principal, stmt string, since time.Time) (int, time.Time) {
	if l == nil {
		return 0, time.Time{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	var oldest time.Time
	for _, r := range l.recs {
		if r.Unit != "" || r.Principal != principal || r.Statement != stmt || !r.Time.After(since) {
			continue
		}
		if n == 0 {
			oldest = r.Time
		}
		n++
	}
	return n, oldest
}

// lastUse is the last change of a unit charged to a statement.
func (l *Ledger) lastUse(principal, stmt, unit string) (time.Time, bool) {
	if l == nil {
		return time.Time{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := len(l.recs) - 1; i >= 0; i-- {
		r := l.recs[i]
		if r.Unit == unit && r.Principal == principal && r.Statement == stmt {
			return r.Time, true
		}
	}
	return time.Time{}, false
}

// cooling lists the units of a statement whose last change is less than d
// ago, with the time their cooldown ends.
func (l *Ledger) cooling(principal, stmt string, d time.Duration, now time.Time) []core.UnitCooling {
	if l == nil || d <= 0 {
		return nil
	}
	l.mu.Lock()
	last := map[string]time.Time{}
	for _, r := range l.recs {
		if r.Unit != "" && r.Principal == principal && r.Statement == stmt {
			last[r.Unit] = r.Time
		}
	}
	l.mu.Unlock()
	var out []core.UnitCooling
	for u, t := range last {
		if until := t.Add(d); until.After(now) {
			out = append(out, core.UnitCooling{Unit: u, Until: until})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Unit < out[j].Unit })
	return out
}

// Add records changes (a budget record has no unit, a cooldown record
// names one) and writes them through.
func (l *Ledger) Add(ctx context.Context, recs []core.UsageRecord) error {
	if l == nil || len(recs) == 0 {
		return nil
	}
	now := l.clock.Now()
	l.mu.Lock()
	l.recs = append(l.recs, recs...)
	sort.SliceStable(l.recs, func(i, j int) bool { return l.recs[i].Time.Before(l.recs[j].Time) })
	cut := 0
	for cut < len(l.recs) && l.recs[cut].Time.Before(now.Add(-keep)) {
		cut++
	}
	l.recs = append([]core.UsageRecord(nil), l.recs[cut:]...)
	l.adds++
	prune := l.adds%100 == 0
	l.mu.Unlock()
	if l.store == nil {
		return nil
	}
	if err := l.store.AddUsage(ctx, recs); err != nil {
		return fmt.Errorf("record policy usage: %w", err)
	}
	if prune {
		_ = l.store.PruneUsage(ctx, now.Add(-keep))
	}
	return nil
}
