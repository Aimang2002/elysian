package registry

import (
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/events"
	"github.com/Aimang2002/operations/internal/probe"
)

// View is a consistent snapshot of one unit.
type View struct {
	ID           core.UnitID        `json:"id"`
	Unit         core.Unit          `json:"unit"`
	Status       core.Status        `json:"status"`
	Capabilities core.CapabilitySet `json:"capabilities"`
	// AutoRepair is spec.auto_repair with the provider default applied.
	AutoRepair bool `json:"auto_repair"`
	// DeleteStops: deleting the unit stops it first (provider-declared).
	DeleteStops bool `json:"delete_stops"`
}

// Ref returns the provider reference of the unit.
func (v View) Ref() core.Ref { return v.Unit.Ref(v.ID.Node) }

type entry struct {
	unit   core.Unit
	status core.Status
	// baseCaps are the provider's capabilities for the unit; caps are
	// baseCaps minus what the current observation does not allow.
	baseCaps    core.CapabilitySet
	caps        core.CapabilitySet
	autoRepair  bool
	deleteStops bool
	// restartLog holds the times of restarts observed within the flapping
	// window; lastRestarts is the provider's counter at the last observation.
	restartLog   []time.Time
	lastRestarts int
	seenRestarts bool
	expiryArmed  bool
	// specFP is the provider's fingerprint of the process-affecting part
	// of the saved spec ("" when the provider does not track it).
	specFP string
}

// derive recomputes what follows from spec and observation: capabilities,
// boot mismatch and the health that is not set by the probe scheduler.
// newInstance reports a different process instance than before. It
// returns the previous health when health changed.
func (e *entry) derive(newInstance bool) (healthFrom core.Health, healthChanged bool) {
	e.caps = e.baseCaps.Without(e.status.Unavailable...)
	bs := e.status.BootSetting
	e.status.BootMismatch = bs != nil && bs.Enabled != e.unit.Spec.Enabled
	up := e.status.Phase == core.PhaseRunning || e.status.Phase == core.PhaseStarting
	from := e.status.Health
	switch {
	case e.unit.Spec.Health != nil:
		// A stopped unit has no health; a new instance starts unknown.
		if (!up || newInstance) && from != core.HealthUnknown {
			e.status.Health, e.status.HealthMessage = core.HealthUnknown, ""
		}
	default:
		want := core.HealthDisabled
		if up && e.status.ProviderHealth != "" {
			want = e.status.ProviderHealth
		}
		if from != want {
			e.status.Health, e.status.HealthMessage = want, ""
		}
	}
	return from, from != e.status.Health
}

// statusFacts is what unit.status_changed reports on.
func statusFacts(s core.Status, caps core.CapabilitySet) string {
	b, _ := json.Marshal(struct {
		R  string
		RP map[string]string
		BS *core.BootSetting
		BM bool
		A  map[string]string
		N  []core.CapabilityNote
		C  core.CapabilitySet
		F  bool
		RR int
		D  string
		PU bool
	}{s.ReasonCode, s.ReasonParams, s.BootSetting, s.BootMismatch, s.Attributes, s.CapabilityNotes, caps, s.Flapping, s.RecentRestarts, s.Drift, s.ProviderUnavailable})
	return string(b)
}

// restartRequired: the running instance was started with a different
// process-affecting configuration than the saved spec.
func (e *entry) restartRequired() bool {
	return e.status.Phase.Active() && e.specFP != "" && e.status.RunFingerprint != "" && e.status.RunFingerprint != e.specFP
}

// Options configures the unit table.
type Options struct {
	// FlapRestarts within FlapWindow make a unit flapping (defaults 3, 10m).
	FlapRestarts int
	FlapWindow   time.Duration
	Node         string
	Providers    *core.Registry[core.Provider]
	Bus          *events.Bus
	Intents      core.IntentStore
	Clock        core.Clock
	Logger       *slog.Logger
}

// Units is the in-memory table of all units: desired state (spec, intent)
// and observed state (status). It computes sync and publishes every state
// change on the event bus. It is safe for concurrent use; it never holds
// its lock while publishing or doing I/O.
type Units struct {
	opts Options
	log  *slog.Logger

	mu      sync.RWMutex
	entries map[core.UnitID]*entry
	byName  map[string]core.UnitID
	intents map[core.UnitID]core.Intent
}

// NewUnits creates an empty table. intents are the persisted intents
// (loaded by the caller after boot detection).
func NewUnits(opts Options, intents map[core.UnitID]core.Intent) *Units {
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if intents == nil {
		intents = map[core.UnitID]core.Intent{}
	}
	if opts.FlapRestarts <= 0 {
		opts.FlapRestarts = 3
	}
	if opts.FlapWindow <= 0 {
		opts.FlapWindow = 10 * time.Minute
	}
	return &Units{opts: opts, log: opts.Logger, entries: map[core.UnitID]*entry{}, byName: map[string]core.UnitID{}, intents: intents}
}

func (u *Units) view(id core.UnitID, e *entry) View {
	return View{ID: id, Unit: e.unit, Status: e.status, Capabilities: e.caps, AutoRepair: e.autoRepair, DeleteStops: e.deleteStops}
}

// Node returns the node name of this table.
func (u *Units) Node() string { return u.opts.Node }

// Get returns a unit by id.
func (u *Units) Get(id core.UnitID) (View, bool) {
	u.mu.RLock()
	defer u.mu.RUnlock()
	e, ok := u.entries[id]
	if !ok {
		return View{}, false
	}
	return u.view(id, e), true
}

// Lookup is Get with a not_found error.
func (u *Units) Lookup(id core.UnitID) (View, error) {
	v, ok := u.Get(id)
	if !ok {
		return View{}, core.Errorf(core.CodeNotFound, "unit %s not found", id)
	}
	return v, nil
}

// GetByName returns a unit by name.
func (u *Units) GetByName(name string) (View, bool) {
	u.mu.RLock()
	id, ok := u.byName[name]
	u.mu.RUnlock()
	if !ok {
		return View{}, false
	}
	return u.Get(id)
}

// List returns all units sorted by id.
func (u *Units) List() []View {
	u.mu.RLock()
	out := make([]View, 0, len(u.entries))
	for id, e := range u.entries {
		out = append(out, u.view(id, e))
	}
	u.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID.String() < out[j].ID.String() })
	return out
}

// Phase returns the current phase of a unit (unknown when absent).
func (u *Units) Phase(id core.UnitID) core.Phase {
	v, ok := u.Get(id)
	if !ok {
		return core.PhaseUnknown
	}
	return v.Status.Phase
}

// InstanceState implements probe.StateFunc: the phase plus an identity of
// the running instance (pid and start time) and its start time.
func (u *Units) InstanceState(id core.UnitID) probe.InstanceState {
	v, ok := u.Get(id)
	if !ok {
		return probe.InstanceState{Phase: core.PhaseUnknown}
	}
	return probe.InstanceState{
		Phase:     v.Status.Phase,
		Instance:  strconv.Itoa(v.Status.PID) + "@" + strconv.FormatInt(v.Status.StartedAt.UnixNano(), 10),
		StartedAt: v.Status.StartedAt,
	}
}

// Upsert adds or replaces a unit's spec. It reports whether the unit is new.
func (u *Units) Upsert(unit core.Unit) (core.UnitID, bool) {
	id := unit.ID(u.opts.Node)
	caps := core.NewCapabilitySet()
	autoRepair := false
	specFP := ""
	deleteStops := true
	if p, ok := u.opts.Providers.Get(unit.Spec.Provider); ok {
		caps = core.UnitCapabilities(p, unit.Ref(u.opts.Node))
		deleteStops = core.StopsBeforeDelete(p)
		if d, ok := p.(core.Defaulter); ok {
			autoRepair = d.Defaults().AutoRepair
		}
		if f, ok := p.(core.ConfigFingerprinter); ok {
			specFP, _ = f.Fingerprint(unit.Raw(u.opts.Node))
		}
	}
	if unit.Spec.AutoRepair != nil {
		autoRepair = *unit.Spec.AutoRepair
	}
	u.mu.Lock()
	e, exists := u.entries[id]
	if !exists {
		intent, ok := u.intents[id]
		if !ok {
			intent = intentFor(unit.Spec.Enabled)
		}
		e = &entry{status: core.Status{
			Observation: core.Observation{ID: id, Phase: core.PhaseUnknown, ObservedAt: u.opts.Clock.Now()},
			Intent:      intent,
		}}
		u.entries[id] = e
		u.byName[unit.Metadata.Name] = id
	}
	if exists && reflect.DeepEqual(e.unit, unit) {
		u.mu.Unlock()
		return id, false
	}
	e.unit, e.baseCaps, e.autoRepair, e.specFP, e.deleteStops = unit, caps, autoRepair, specFP, deleteStops
	e.status.RestartRequired = e.restartRequired()
	if unit.Spec.Health != nil && (e.status.Health == core.HealthDisabled || e.status.Health == "") {
		e.status.Health = core.HealthUnknown
	}
	e.derive(false)
	from := e.status.Sync
	u.setSync(e)
	to := e.status.Sync
	u.mu.Unlock()
	kind := core.SpecUpdated
	if !exists {
		kind = core.SpecAdded
	}
	u.publish(core.Event{Type: core.EventUnitSpecChanged, Unit: id, Data: map[string]any{"change": string(kind)}})
	if exists && from != to {
		u.publishSync(id, from, to)
	}
	return id, !exists
}

// Remove deletes a unit from the table.
func (u *Units) Remove(ctx context.Context, id core.UnitID) {
	u.mu.Lock()
	e, ok := u.entries[id]
	if ok {
		delete(u.entries, id)
		delete(u.byName, e.unit.Metadata.Name)
		delete(u.intents, id)
	}
	u.mu.Unlock()
	if !ok {
		return
	}
	if u.opts.Intents != nil {
		if err := u.opts.Intents.DeleteIntent(ctx, id); err != nil {
			u.log.Error("delete intent", "unit", id, "err", err)
		}
	}
	u.publish(core.Event{Type: core.EventUnitSpecChanged, Unit: id, Data: map[string]any{"change": string(core.SpecRemoved)}})
}

func intentFor(enabled bool) core.Intent {
	if enabled {
		return core.IntentRunning
	}
	return core.IntentStopped
}

func (u *Units) syncOf(e *entry) core.Sync {
	return core.ComputeSync(core.SyncInput{
		ProviderUnavailable: e.status.ProviderUnavailable,
		Enabled:             e.unit.Spec.Enabled, Intent: e.status.Intent, Phase: e.status.Phase,
		Health: e.status.Health, Completed: e.status.Completed,
	})
}

// setSync computes sync and the drift kind.
func (u *Units) setSync(e *entry) {
	e.status.Sync = u.syncOf(e)
	e.status.Drift = core.DriftOf(e.status.Sync, e.status.Intent)
}

// trackRestarts records restarts observed since the last observation and
// updates the flapping flag. Restarts that happened before the manager
// first saw the unit are not "recent". An observation in phase unknown
// (provider unavailable, container missing) carries no counter: it keeps
// the baseline, or the next real counter would count the unit's whole
// history as restarts that just happened.
func (u *Units) trackRestarts(e *entry, restarts int, phase core.Phase, now time.Time) {
	if phase == core.PhaseUnknown {
		u.pruneRestarts(e, now)
		return
	}
	if e.seenRestarts && restarts > e.lastRestarts {
		for i := 0; i < restarts-e.lastRestarts && i < 100; i++ {
			e.restartLog = append(e.restartLog, now)
		}
	}
	e.lastRestarts, e.seenRestarts = restarts, true
	u.pruneRestarts(e, now)
}

func (u *Units) pruneRestarts(e *entry, now time.Time) {
	keep := e.restartLog[:0]
	for _, t := range e.restartLog {
		if now.Sub(t) < u.opts.FlapWindow {
			keep = append(keep, t)
		}
	}
	e.restartLog = keep
	e.status.RecentRestarts = len(keep)
	e.status.Flapping = len(keep) >= u.opts.FlapRestarts
	e.status.RestartWindowSeconds = 0
	if e.status.ProviderUnavailable {
		// Nothing can be said about a unit its provider cannot observe;
		// the log is kept and counts again once the provider is back.
		e.status.RecentRestarts, e.status.Flapping = 0, false
		return
	}
	if len(keep) > 0 {
		e.status.RestartWindowSeconds = int(u.opts.FlapWindow / time.Second)
	}
}

// expireRestarts re-evaluates flapping when the oldest recent restart
// leaves the window (a quiet unit gets no observation to do it).
func (u *Units) expireRestarts(id core.UnitID) {
	u.mu.Lock()
	e, ok := u.entries[id]
	if !ok {
		u.mu.Unlock()
		return
	}
	before := statusFacts(e.status, e.caps)
	u.pruneRestarts(e, u.opts.Clock.Now())
	changed := statusFacts(e.status, e.caps) != before
	next := u.nextExpiry(e)
	e.expiryArmed = next > 0
	u.mu.Unlock()
	if changed {
		u.publish(core.Event{Type: core.EventUnitStatusChanged, Unit: id, Data: map[string]any{"flapping": false}})
	}
	if next > 0 {
		u.opts.Clock.AfterFunc(next, func() { u.expireRestarts(id) })
	}
}

// nextExpiry is when the oldest recent restart leaves the window (0: none).
func (u *Units) nextExpiry(e *entry) time.Duration {
	if len(e.restartLog) == 0 {
		return 0
	}
	d := u.opts.FlapWindow - u.opts.Clock.Now().Sub(e.restartLog[0]) + time.Millisecond
	if d <= 0 {
		d = time.Millisecond
	}
	return d
}

// Observe records a provider observation.
func (u *Units) Observe(obs core.Observation) {
	u.mu.Lock()
	e, ok := u.entries[obs.ID]
	if !ok {
		u.mu.Unlock()
		return
	}
	prev := e.status.Observation
	if obs.ObservedAt.IsZero() {
		obs.ObservedAt = u.opts.Clock.Now()
	}
	factsBefore := statusFacts(e.status, e.caps)
	e.status.Observation = obs
	// A new process instance starts with unknown health (the previous
	// instance's result says nothing about it); a stopped unit has none.
	newInstance := obs.PID != 0 && (prev.PID != obs.PID || !prev.StartedAt.Equal(obs.StartedAt))
	u.trackRestarts(e, obs.Restarts, obs.Phase, obs.ObservedAt)
	var armIn time.Duration
	if !e.expiryArmed {
		if armIn = u.nextExpiry(e); armIn > 0 {
			e.expiryArmed = true
		}
	}
	healthFrom, healthChanged := e.derive(newInstance)
	healthTo, healthMsg := e.status.Health, e.status.HealthMessage
	factsChanged := statusFacts(e.status, e.caps) != factsBefore
	bootMismatch := e.status.BootMismatch
	e.status.RestartRequired = e.restartRequired()
	fromSync := e.status.Sync
	u.setSync(e)
	toSync := e.status.Sync
	u.mu.Unlock()
	if armIn > 0 {
		u.opts.Clock.AfterFunc(armIn, func() { u.expireRestarts(obs.ID) })
	}

	changed := prev.Phase != obs.Phase || prev.PID != obs.PID || prev.Restarts != obs.Restarts ||
		!prev.NextRestartAt.Equal(obs.NextRestartAt) || prev.Adopted != obs.Adopted || prev.Message != obs.Message
	if changed {
		data := map[string]any{"from": string(prev.Phase), "to": string(obs.Phase), "restarts": obs.Restarts}
		if obs.PID > 0 {
			data["pid"] = obs.PID
		}
		if obs.Adopted {
			data["adopted"] = true
		}
		if !obs.NextRestartAt.IsZero() {
			data["next_restart_at"] = obs.NextRestartAt
		}
		if obs.Exit != nil {
			data["exit"] = obs.Exit
		}
		if obs.Message != "" {
			data["message"] = obs.Message
		}
		u.publish(core.Event{Type: core.EventUnitPhaseChanged, Unit: obs.ID, Data: data})
		u.log.Info("unit phase", "unit", obs.ID, "from", prev.Phase, "to", obs.Phase, "pid", obs.PID,
			"adopted", obs.Adopted, "restarts", obs.Restarts, "message", obs.Message)
	}
	if healthChanged {
		data := map[string]any{"from": string(healthFrom), "to": string(healthTo)}
		if healthMsg != "" {
			data["message"] = healthMsg
		}
		u.publish(core.Event{Type: core.EventUnitHealthChanged, Unit: obs.ID, Data: data})
	}
	if factsChanged {
		u.publish(core.Event{Type: core.EventUnitStatusChanged, Unit: obs.ID, Data: map[string]any{
			"reason_code": obs.ReasonCode, "boot_mismatch": bootMismatch}})
	}
	if fromSync != toSync {
		u.publishSync(obs.ID, fromSync, toSync)
	}
}

// SetWaiting records the dependency the reconciler waits for before it
// repairs the unit ("" when it waits for nothing) and announces a change
// with unit.status_changed.
func (u *Units) SetWaiting(id core.UnitID, dependency string) {
	u.mu.Lock()
	e, ok := u.entries[id]
	if !ok || e.status.WaitingFor == dependency {
		u.mu.Unlock()
		return
	}
	e.status.WaitingFor = dependency
	reason := e.status.ReasonCode
	mismatch := e.status.BootMismatch
	u.mu.Unlock()
	u.publish(core.Event{Type: core.EventUnitStatusChanged, Unit: id, Data: map[string]any{
		"reason_code": reason, "boot_mismatch": mismatch, "waiting_for": dependency}})
}

// ObserveError marks a unit unknown because its provider failed.
func (u *Units) ObserveError(id core.UnitID, err error) {
	v, ok := u.Get(id)
	if !ok {
		return
	}
	obs := v.Status.Observation
	obs.Phase = core.PhaseUnknown
	obs.Message = "provider error: " + err.Error()
	obs.ObservedAt = u.opts.Clock.Now()
	u.Observe(obs)
}

// SetHealth implements probe.HealthSink.
func (u *Units) SetHealth(id core.UnitID, h core.Health, message string) {
	u.mu.Lock()
	e, ok := u.entries[id]
	if !ok || e.unit.Spec.Health == nil {
		u.mu.Unlock()
		return
	}
	from := e.status.Health
	e.status.Health, e.status.HealthMessage = h, message
	fromSync := e.status.Sync
	u.setSync(e)
	toSync := e.status.Sync
	u.mu.Unlock()
	if from != h {
		data := map[string]any{"from": string(from), "to": string(h)}
		if message != "" {
			data["message"] = message
		}
		u.publish(core.Event{Type: core.EventUnitHealthChanged, Unit: id, Data: data})
		u.log.Info("unit health", "unit", id, "from", from, "to", h, "message", message)
	}
	if fromSync != toSync {
		u.publishSync(id, fromSync, toSync)
	}
}

// PresetIntent sets the intent a unit will have when it appears (an
// adopted container's current state); for an existing unit it is
// SetIntent. DropPresetIntent undoes it when the unit was not created.
func (u *Units) PresetIntent(ctx context.Context, id core.UnitID, intent core.Intent, actor string) error {
	u.mu.Lock()
	_, exists := u.entries[id]
	if !exists {
		u.intents[id] = intent
	}
	u.mu.Unlock()
	if exists {
		return u.SetIntent(ctx, id, intent, actor)
	}
	if u.opts.Intents != nil {
		if err := u.opts.Intents.SaveIntent(ctx, id, intent); err != nil {
			return core.WrapError(core.CodeInternal, err, "persist intent of %s", id)
		}
	}
	return nil
}

// DropPresetIntent forgets a preset intent of a unit that does not exist.
func (u *Units) DropPresetIntent(ctx context.Context, id core.UnitID) {
	u.mu.Lock()
	_, exists := u.entries[id]
	if !exists {
		delete(u.intents, id)
	}
	u.mu.Unlock()
	if !exists && u.opts.Intents != nil {
		_ = u.opts.Intents.DeleteIntent(ctx, id)
	}
}

// SetIntent changes and persists a unit's intent.
func (u *Units) SetIntent(ctx context.Context, id core.UnitID, intent core.Intent, actor string) error {
	u.mu.Lock()
	e, ok := u.entries[id]
	if !ok {
		u.mu.Unlock()
		return core.Errorf(core.CodeNotFound, "unit %s not found", id)
	}
	e.status.Intent = intent
	u.intents[id] = intent
	fromSync := e.status.Sync
	u.setSync(e)
	toSync := e.status.Sync
	u.mu.Unlock()
	if u.opts.Intents != nil {
		if err := u.opts.Intents.SaveIntent(ctx, id, intent); err != nil {
			return core.WrapError(core.CodeInternal, err, "persist intent of %s", id)
		}
	}
	if fromSync != toSync {
		u.publishSyncActor(id, fromSync, toSync, actor)
	}
	return nil
}

func (u *Units) publishSync(id core.UnitID, from, to core.Sync) { u.publishSyncActor(id, from, to, "") }

func (u *Units) publishSyncActor(id core.UnitID, from, to core.Sync, actor string) {
	if from == "" {
		return
	}
	u.publish(core.Event{Type: core.EventUnitSyncChanged, Unit: id, Actor: actor, Data: map[string]any{"from": string(from), "to": string(to)}})
}

func (u *Units) publish(ev core.Event) {
	if u.opts.Bus != nil {
		u.opts.Bus.Publish(ev)
	}
}
