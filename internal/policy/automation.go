package policy

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/Aimang2002/operations/internal/core"
)

// automationKey is the settings key of the switch.
const automationKey = "automation"

// Switch is the global automation switch (SPEC-0007 3.1, ai-access.md
// section 7). Its state is persisted, so a paused panel stays paused
// across restarts. Who may pause or resume is the policy's business (the
// routes need automation:pause, and automation:resume is in the forbidden
// zone); the switch itself only keeps the state.
type Switch struct {
	store core.SettingsStore
	clock core.Clock

	// setMu serializes changes (it is held while saving); mu only guards
	// the state, so readers never wait for the store.
	setMu sync.Mutex
	mu    sync.Mutex
	state core.Automation
}

// NewSwitch loads the persisted state (store nil: memory only, running).
func NewSwitch(ctx context.Context, store core.SettingsStore, clock core.Clock) (*Switch, error) {
	if clock == nil {
		clock = core.SystemClock{}
	}
	s := &Switch{store: store, clock: clock}
	if store == nil {
		return s, nil
	}
	v, ok, err := store.GetSetting(ctx, automationKey)
	if err != nil {
		return nil, fmt.Errorf("load automation switch: %w", err)
	}
	if ok {
		if err := json.Unmarshal([]byte(v), &s.state); err != nil {
			// Fail closed: an unreadable state is a paused one.
			s.state = core.Automation{Paused: true, Reason: "unreadable saved state: " + err.Error()}
		}
	}
	return s, nil
}

// State returns the current state.
func (s *Switch) State() core.Automation {
	if s == nil {
		return core.Automation{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Paused reports whether automation is paused.
func (s *Switch) Paused() bool { return s.State().Paused }

// Set pauses (paused true) or resumes automation on behalf of p and
// persists it. It returns the new state and whether it changed.
func (s *Switch) Set(ctx context.Context, paused bool, p core.Principal, reason string) (core.Automation, bool, error) {
	s.setMu.Lock()
	defer s.setMu.Unlock()
	cur := s.State()
	if cur.Paused == paused {
		return cur, false, nil
	}
	next := core.Automation{Paused: paused, Since: s.clock.Now(), By: p.String(), ByName: p.Name, Reason: reason}
	if s.store != nil {
		b, err := json.Marshal(next)
		if err != nil {
			return cur, false, err
		}
		if err := s.store.SetSetting(ctx, automationKey, string(b)); err != nil {
			return cur, false, fmt.Errorf("save automation switch: %w", err)
		}
	}
	s.mu.Lock()
	s.state = next
	s.mu.Unlock()
	return next, true, nil
}
