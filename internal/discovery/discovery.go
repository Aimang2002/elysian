// Package discovery keeps the inbox of objects that providers know about
// but no unit manages (spec 0003 A9, overview 3.2): it asks every
// Discoverer on start, whenever the provider signals a change and on a
// timer; it leaves out managed objects (a unit with the same provider and
// ref) and ignored ones (the ignore list in the state store); it publishes
// discovered.changed when what the inbox shows changes; and it executes
// the steps of discovered.* jobs.
package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/events"
	"github.com/Aimang2002/elysian/internal/registry"
)

// DefaultInterval is the fallback rediscovery interval.
const DefaultInterval = 60 * time.Second

// Options configures the service.
type Options struct {
	Providers *core.Registry[core.Provider]
	Units     *registry.Units
	Specs     core.SpecStore
	Store     core.IgnoreStore
	Bus       *events.Bus
	Clock     core.Clock
	Logger    *slog.Logger
	// Intervals are the per-provider rediscovery intervals (default
	// DefaultInterval).
	Intervals map[string]time.Duration
	// Timeout bounds one Discover call (default 30s).
	Timeout time.Duration
	// Debounce groups bursts of change signals (default 200ms).
	Debounce time.Duration
}

// ProviderState says whether a discovering provider could be asked.
type ProviderState struct {
	Provider     string            `json:"provider"`
	Available    bool              `json:"available"`
	Count        int               `json:"count"`
	ReasonCode   string            `json:"reason_code,omitempty"`
	ReasonParams map[string]string `json:"reason_params,omitempty"`
}

// Ignored is an ignore-list entry with whether the object exists now.
type Ignored struct {
	core.IgnoredObject
	Present    bool              `json:"present"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

// Inbox is what GET /discovered returns.
type Inbox struct {
	Items     []core.Discovered `json:"items"`
	Providers []ProviderState   `json:"providers"`
	Count     int               `json:"count"`
	Ignored   []Ignored         `json:"ignored,omitempty"`
}

// Status is where an object stands.
type Status int

// Object states.
const (
	Missing Status = iota // no provider reports it (or it cannot be asked)
	InInbox
	Adopted
	IgnoredObject
)

// Service is the discovery service.
type Service struct {
	opts Options
	log  *slog.Logger

	mu      sync.Mutex
	raw     map[string][]core.Discovered // last successful result per provider
	errs    map[string]error             // last failure per provider (nil: available)
	asked   map[string]bool
	ignored map[core.ObjectRef]core.IgnoredObject
	lastFP  string
	loaded  bool

	// adoptMu makes "the name is free" and writing the spec one step:
	// adopt steps run in parallel and Put replaces an existing unit.
	adoptMu sync.Mutex
}

// New creates the service; Run starts it.
func New(opts Options) *Service {
	if opts.Clock == nil {
		opts.Clock = core.SystemClock{}
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 30 * time.Second
	}
	if opts.Debounce <= 0 {
		opts.Debounce = 200 * time.Millisecond
	}
	return &Service{opts: opts, log: opts.Logger.With("component", "discovery"),
		raw: map[string][]core.Discovered{}, errs: map[string]error{}, asked: map[string]bool{},
		ignored: map[core.ObjectRef]core.IgnoredObject{}}
}

// discoverers returns the registered providers that discover, by kind.
func (s *Service) discoverers() map[string]core.Discoverer {
	out := map[string]core.Discoverer{}
	for _, kind := range s.opts.Providers.Names() {
		p, _ := s.opts.Providers.Get(kind)
		if d, ok := p.(core.Discoverer); ok {
			out[kind] = d
		}
	}
	return out
}

// Load reads the ignore list (Run does it too; tests and the API may call
// it earlier).
func (s *Service) Load(ctx context.Context) error {
	list, err := s.opts.Store.ListIgnored(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.ignored = map[core.ObjectRef]core.IgnoredObject{}
	for _, o := range list {
		s.ignored[core.ObjectRef{Provider: o.Provider, Name: o.Name}] = o
	}
	s.loaded = true
	s.mu.Unlock()
	return nil
}

// Run discovers until ctx is done.
func (s *Service) Run(ctx context.Context) error {
	if err := s.Load(ctx); err != nil {
		return fmt.Errorf("load ignore list: %w", err)
	}
	var sub *events.Subscription
	if s.opts.Bus != nil {
		sub = s.opts.Bus.Subscribe("discovery", 256, events.TypeFilter(core.EventUnitSpecChanged))
		defer sub.Close()
	}
	// The per-provider loops end with this run, also when it panics (it
	// runs again, SPEC-0013 A6).
	lctx, stopLoops := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() { stopLoops(); wg.Wait() }()
	for kind, d := range s.discoverers() {
		core.GoLoop(lctx, &wg, "discovery."+kind, func(ctx context.Context) { s.loop(ctx, kind, d) })
	}
	if sub != nil {
		// A unit added or removed moves an object out of or back into
		// the inbox without asking the provider.
		for {
			select {
			case <-ctx.Done():
				wg.Wait()
				return nil
			case _, ok := <-sub.C():
				if !ok {
					<-ctx.Done()
					wg.Wait()
					return nil
				}
				s.publishIfChanged()
			}
		}
	}
	<-ctx.Done()
	wg.Wait()
	return nil
}

func (s *Service) loop(ctx context.Context, kind string, d core.Discoverer) {
	interval := s.opts.Intervals[kind]
	if interval <= 0 {
		interval = DefaultInterval
	}
	var changes <-chan struct{}
	if n, ok := d.(core.DiscoveryNotifier); ok {
		changes = n.DiscoveryChanges()
	}
	t := s.opts.Clock.NewTicker(interval)
	defer t.Stop()
	s.refresh(ctx, kind, d)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
		case <-changes:
			// Let a burst of events (create, start, ...) settle.
			select {
			case <-ctx.Done():
				return
			case <-time.After(s.opts.Debounce):
			}
		drain:
			for {
				select {
				case <-changes:
				default:
					break drain
				}
			}
		}
		s.refresh(ctx, kind, d)
	}
}

// refresh asks one provider.
func (s *Service) refresh(ctx context.Context, kind string, d core.Discoverer) {
	cctx, cancel := context.WithTimeout(ctx, s.opts.Timeout)
	items, err := d.Discover(cctx)
	cancel()
	if ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	s.asked[kind] = true
	if err != nil {
		if s.errs[kind] == nil {
			s.log.Warn("discovery failed", "provider", kind, "err", err)
		}
		s.errs[kind] = err
		s.raw[kind] = nil
	} else {
		s.errs[kind] = nil
		s.raw[kind] = items
	}
	s.mu.Unlock()
	s.publishIfChanged()
}

// Refresh asks every discovering provider now (the API calls it after a
// change it made, tests call it to avoid waiting).
func (s *Service) Refresh(ctx context.Context) {
	for kind, d := range s.discoverers() {
		s.refresh(ctx, kind, d)
	}
}

// adoptedBy returns the unit managing d, if any.
func (s *Service) adoptedBy(d core.Discovered) (core.UnitID, bool) {
	for _, v := range s.opts.Units.List() {
		if v.Unit.Spec.Provider != d.Provider {
			continue
		}
		sec, _ := v.Unit.Spec.Config[d.Provider].(map[string]any)
		if refMatches(sec, d.Ref) {
			return v.ID, true
		}
	}
	return core.UnitID{}, false
}

func refMatches(sec, ref map[string]any) bool {
	if sec == nil || len(ref) == 0 {
		return false
	}
	norm := func(v any) string { return strings.TrimPrefix(fmt.Sprint(v), "/") }
	for k, v := range ref {
		if sec[k] == nil || norm(sec[k]) != norm(v) {
			return false
		}
	}
	return true
}

// Snapshot builds the inbox; provider "" means all.
func (s *Service) Snapshot(provider string, includeIgnored bool) Inbox {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked(provider, includeIgnored)
}

func (s *Service) snapshotLocked(provider string, includeIgnored bool) Inbox {
	in := Inbox{Items: []core.Discovered{}, Providers: []ProviderState{}}
	kinds := make([]string, 0, len(s.asked))
	for k := range s.discoverers() {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	present := map[core.ObjectRef]core.Discovered{}
	for _, kind := range kinds {
		if provider != "" && kind != provider {
			continue
		}
		st := ProviderState{Provider: kind, Available: s.asked[kind] && s.errs[kind] == nil}
		if err := s.errs[kind]; err != nil {
			var re *core.ReasonError
			if errors.As(err, &re) {
				st.ReasonCode, st.ReasonParams = re.Code, re.Params
			} else {
				st.ReasonCode, st.ReasonParams = "provider_unavailable", map[string]string{"detail": err.Error()}
			}
		} else if !s.asked[kind] {
			st.ReasonCode = "not_asked_yet"
		}
		for _, d := range s.raw[kind] {
			ref := core.ObjectRef{Provider: kind, Name: d.Name}
			present[ref] = d
			if _, ign := s.ignored[ref]; ign {
				continue
			}
			if _, adopted := s.adoptedBy(d); adopted {
				continue
			}
			in.Items = append(in.Items, d)
			st.Count++
		}
		in.Providers = append(in.Providers, st)
	}
	in.Count = len(in.Items)
	if includeIgnored {
		in.Ignored = []Ignored{}
		for ref, o := range s.ignored {
			if provider != "" && ref.Provider != provider {
				continue
			}
			ig := Ignored{IgnoredObject: o}
			if d, ok := present[ref]; ok {
				ig.Present, ig.Attributes = true, d.Attributes
			}
			in.Ignored = append(in.Ignored, ig)
		}
		sort.Slice(in.Ignored, func(i, j int) bool {
			a, b := in.Ignored[i], in.Ignored[j]
			return a.Provider+"/"+a.Name < b.Provider+"/"+b.Name
		})
	}
	return in
}

// publishIfChanged publishes discovered.changed when what the inbox shows
// changed (objects, attributes, state, provider availability, ignored).
func (s *Service) publishIfChanged() {
	s.mu.Lock()
	in := s.snapshotLocked("", true)
	b, _ := json.Marshal(in)
	fp := string(b)
	changed := fp != s.lastFP
	s.lastFP = fp
	s.mu.Unlock()
	if !changed || s.opts.Bus == nil {
		return
	}
	per := map[string]any{}
	for _, p := range in.Providers {
		per[p.Provider] = p.Count
	}
	s.opts.Bus.Publish(core.Event{Type: core.EventDiscoveredChanged, Data: map[string]any{"count": in.Count, "providers": per}})
}

// Lookup says where an object stands; for Adopted it returns the unit.
func (s *Service) Lookup(ref core.ObjectRef) (core.Discovered, Status, core.UnitID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ign := s.ignored[ref]; ign {
		d, _ := s.findLocked(ref)
		return d, IgnoredObject, core.UnitID{}
	}
	d, ok := s.findLocked(ref)
	if !ok {
		return core.Discovered{}, Missing, core.UnitID{}
	}
	if id, adopted := s.adoptedBy(d); adopted {
		return d, Adopted, id
	}
	return d, InInbox, core.UnitID{}
}

func (s *Service) findLocked(ref core.ObjectRef) (core.Discovered, bool) {
	for _, d := range s.raw[ref.Provider] {
		if d.Name == ref.Name {
			return d, true
		}
	}
	return core.Discovered{}, false
}

// Ignore adds an object to the ignore list.
func (s *Service) Ignore(ctx context.Context, ref core.ObjectRef, actor string) error {
	o := core.IgnoredObject{Provider: ref.Provider, Name: ref.Name, IgnoredAt: s.opts.Clock.Now(), Actor: actor}
	if err := s.opts.Store.Ignore(ctx, o); err != nil {
		return err
	}
	s.mu.Lock()
	s.ignored[ref] = o
	s.mu.Unlock()
	s.publishIfChanged()
	return nil
}

// Unignore removes an object from the ignore list.
func (s *Service) Unignore(ctx context.Context, ref core.ObjectRef) error {
	if err := s.opts.Store.Unignore(ctx, ref.Provider, ref.Name); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.ignored, ref)
	s.mu.Unlock()
	s.publishIfChanged()
	return nil
}

// IsIgnored reports whether ref is on the ignore list.
func (s *Service) IsIgnored(ref core.ObjectRef) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.ignored[ref]
	return ok
}

// --- building units --------------------------------------------------------

// Overrides are what the user may change when adopting.
type Overrides struct {
	Name      *string `json:"name,omitempty"`
	Title     *string `json:"title,omitempty"`
	Group     *string `json:"group,omitempty"`
	Enabled   *bool   `json:"enabled,omitempty"`
	Protected *bool   `json:"protected,omitempty"`
}

// BuildUnit makes the unit adopting d: the suggested spec fragment with
// the overrides applied. It does not validate.
func BuildUnit(d core.Discovered, o Overrides) core.Unit {
	u := core.Unit{APIVersion: core.APIVersion, Kind: core.KindUnit,
		Metadata: core.Metadata{Name: d.SuggestedName},
		Spec:     core.Spec{Provider: d.Provider, Config: map[string]any{}}}
	for k, v := range d.Suggested {
		if k == "enabled" {
			u.Spec.Enabled, _ = v.(bool)
			continue
		}
		u.Spec.Config[k] = v
	}
	if o.Name != nil {
		u.Metadata.Name = *o.Name
	}
	if o.Title != nil {
		u.Metadata.Title = *o.Title
	}
	if o.Group != nil {
		u.Metadata.Group = *o.Group
	}
	if o.Enabled != nil {
		u.Spec.Enabled = *o.Enabled
	}
	if o.Protected != nil {
		u.Spec.Protected = *o.Protected
	}
	return u
}

// IntentFor is the intent a unit adopting an object in phase ph starts
// with: running when the object runs now (or is restarting into running),
// stopped otherwise. Adopting therefore never creates a drift by itself.
func IntentFor(ph core.Phase) core.Intent {
	switch ph {
	case core.PhaseRunning, core.PhaseStarting, core.PhaseBackoff:
		return core.IntentRunning
	}
	return core.IntentStopped
}

// CheckAdopt reports why u cannot adopt ref, as a step error (nil: it
// can): the object must be in the inbox, the name valid and free.
func (s *Service) CheckAdopt(ref core.ObjectRef, u core.Unit) *core.StepError {
	switch _, st, id := s.Lookup(ref); st {
	case Missing:
		return &core.StepError{Code: core.StepErrNotFound, Msg: fmt.Sprintf("%s is not discovered (it may have been removed or renamed)", ref)}
	case IgnoredObject:
		return &core.StepError{Code: core.StepErrIgnored, Msg: fmt.Sprintf("%s is ignored; unignore it first", ref)}
	case Adopted:
		return &core.StepError{Code: core.StepErrAlreadyAdopted, Params: map[string]string{"unit": id.String()}, Msg: fmt.Sprintf("%s is already managed by %s", ref, id)}
	}
	if err := core.ValidateUnitName(u.Metadata.Name); err != nil {
		return &core.StepError{Code: core.StepErrInvalidName, Params: map[string]string{"value": u.Metadata.Name}, Msg: err.Error()}
	}
	if _, taken := s.opts.Units.GetByName(u.Metadata.Name); taken {
		return &core.StepError{Code: core.StepErrDuplicate, Params: map[string]string{"value": u.Metadata.Name}, Msg: fmt.Sprintf("a unit named %q exists", u.Metadata.Name)}
	}
	return nil
}

// --- job step executors ------------------------------------------------------

func actorOf(ctx context.Context) string {
	if p, ok := core.PrincipalFrom(ctx); ok {
		return p.String()
	}
	return ""
}

// ExecAdopt writes the unit of one discovered.adopt step after checking
// it still applies. Adopting never touches the object itself.
func (s *Service) ExecAdopt(ctx context.Context, it core.JobItem) error {
	if it.Spec == nil {
		return &core.StepError{Code: core.StepErrFailed, Msg: "no spec"}
	}
	s.adoptMu.Lock()
	defer s.adoptMu.Unlock()
	if se := s.CheckAdopt(it.Object, *it.Spec); se != nil {
		return se
	}
	// The registry follows the spec store asynchronously; look at the
	// store itself for a unit already referencing the object.
	if units, err := s.opts.Specs.List(ctx); err == nil {
		d, _, _ := s.Lookup(it.Object)
		for _, u := range units {
			sec, _ := u.Spec.Config[it.Object.Provider].(map[string]any)
			if u.Spec.Provider == it.Object.Provider && refMatches(sec, d.Ref) {
				id := core.UnitID{Node: s.opts.Units.Node(), Provider: u.Spec.Provider, Name: u.Metadata.Name}
				return &core.StepError{Code: core.StepErrAlreadyAdopted, Params: map[string]string{"unit": id.String()},
					Msg: fmt.Sprintf("%s is already managed by %s", it.Object, u.Metadata.Name)}
			}
		}
	}
	if _, err := s.opts.Specs.Get(ctx, it.Spec.Metadata.Name); err == nil {
		return &core.StepError{Code: core.StepErrDuplicate, Params: map[string]string{"value": it.Spec.Metadata.Name}, Msg: fmt.Sprintf("a unit named %q exists", it.Spec.Metadata.Name)}
	}
	d, _, _ := s.Lookup(it.Object)
	id := it.Spec.ID(s.opts.Units.Node())
	if err := s.opts.Units.PresetIntent(ctx, id, IntentFor(d.Phase), actorOf(ctx)); err != nil {
		return err
	}
	if err := s.opts.Specs.Put(ctx, *it.Spec); err != nil {
		s.opts.Units.DropPresetIntent(ctx, id)
		return err
	}
	return nil
}

// ExecIgnore runs one discovered.ignore step.
func (s *Service) ExecIgnore(ctx context.Context, it core.JobItem) error {
	return s.Ignore(ctx, it.Object, actorOf(ctx))
}

// ExecUnignore runs one discovered.unignore step.
func (s *Service) ExecUnignore(ctx context.Context, it core.JobItem) error {
	return s.Unignore(ctx, it.Object)
}
