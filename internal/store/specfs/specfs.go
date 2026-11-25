// Package specfs implements core.SpecStore on a directory of YAML files
// (units.d/*.yaml). A file may contain several unit documents separated by
// "---". Writes are atomic (temp file + rename); the directory is watched
// so that external edits take effect immediately; a file that fails to
// load never replaces its last valid units.
package specfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"gopkg.in/yaml.v3"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/fsutil"
)

// Options configures a Store.
type Options struct {
	// Dir is the units.d directory; it is created when missing.
	Dir string
	// Validator performs semantic validation (providers, probes,
	// dependencies). When nil only structural checks run.
	Validator core.SpecValidator
	Clock     core.Clock
	Logger    *slog.Logger
	// Debounce delays reloading after a file system event (default 200ms).
	Debounce time.Duration
}

type fileState struct {
	units   []core.Unit
	problem *core.SpecProblem
}

type subscriber struct {
	ch  chan core.SpecChange
	ctx context.Context
}

// Store is a directory-backed spec store. It is safe for concurrent use.
type Store struct {
	opts Options

	// loadMu serializes reloads and writes so changes are emitted in order.
	loadMu sync.Mutex

	mu    sync.RWMutex
	files map[string]*fileState
	subs  map[*subscriber]struct{}
}

var _ core.SpecStore = (*Store)(nil)

// Open creates the directory if needed and loads it.
func Open(opts Options) (*Store, error) {
	if opts.Clock == nil {
		opts.Clock = core.SystemClock{}
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.Debounce <= 0 {
		opts.Debounce = 200 * time.Millisecond
	}
	if err := os.MkdirAll(opts.Dir, 0o750); err != nil {
		return nil, fmt.Errorf("create spec directory: %w", err)
	}
	s := &Store{opts: opts, files: map[string]*fileState{}, subs: map[*subscriber]struct{}{}}
	s.loadMu.Lock()
	defer s.loadMu.Unlock()
	if _, err := s.reloadLocked(); err != nil {
		return nil, err
	}
	return s, nil
}

// Dir returns the directory.
func (s *Store) Dir() string { return s.opts.Dir }

// Run watches the directory until ctx is done and reloads on changes.
func (s *Store) Run(ctx context.Context) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("watch spec directory: %w", err)
	}
	defer w.Close()
	if err := w.Add(s.opts.Dir); err != nil {
		return fmt.Errorf("watch spec directory: %w", err)
	}
	// Catch changes made between Open and the watch being established.
	s.Reload()
	var timer *time.Timer
	var fire <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return nil
		case ev, ok := <-w.Events:
			if !ok {
				return nil
			}
			if !relevant(filepath.Base(ev.Name)) {
				continue
			}
			if timer == nil {
				timer = time.NewTimer(s.opts.Debounce)
			} else {
				timer.Reset(s.opts.Debounce)
			}
			fire = timer.C
		case err, ok := <-w.Errors:
			if !ok {
				return nil
			}
			s.opts.Logger.Warn("spec directory watch error", "err", err)
		case <-fire:
			fire = nil
			s.Reload()
		}
	}
}

// Reload rereads the directory and emits the resulting changes.
func (s *Store) Reload() {
	s.loadMu.Lock()
	defer s.loadMu.Unlock()
	changes, err := s.reloadLocked()
	if err != nil {
		s.opts.Logger.Error("reload specs", "err", err)
		return
	}
	s.emit(changes)
}

func relevant(base string) bool {
	if strings.HasPrefix(base, ".") {
		return false
	}
	ext := filepath.Ext(base)
	return ext == ".yaml" || ext == ".yml"
}

// Watch implements core.SpecStore.
func (s *Store) Watch(ctx context.Context) (<-chan core.SpecChange, error) {
	sub := &subscriber{ch: make(chan core.SpecChange, 64), ctx: ctx}
	s.mu.Lock()
	s.subs[sub] = struct{}{}
	s.mu.Unlock()
	go func() {
		<-ctx.Done()
		s.mu.Lock()
		delete(s.subs, sub)
		s.mu.Unlock()
	}()
	return sub.ch, nil
}

// emit delivers changes to subscribers; called with loadMu held so that
// order is preserved. It never holds mu while sending.
func (s *Store) emit(changes []core.SpecChange) {
	if len(changes) == 0 {
		return
	}
	s.mu.RLock()
	subs := make([]*subscriber, 0, len(s.subs))
	for sub := range s.subs {
		subs = append(subs, sub)
	}
	s.mu.RUnlock()
	for _, sub := range subs {
		for _, c := range changes {
			select {
			case sub.ch <- c:
			case <-sub.ctx.Done():
			}
		}
	}
}

// List implements core.SpecStore.
func (s *Store) List(context.Context) ([]core.Unit, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.allLocked(), nil
}

func (s *Store) allLocked() []core.Unit {
	var out []core.Unit
	for _, f := range s.files {
		out = append(out, f.units...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Metadata.Name < out[j].Metadata.Name })
	return out
}

// Get implements core.SpecStore.
func (s *Store) Get(_ context.Context, name string) (core.Unit, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, f := range s.files {
		for _, u := range f.units {
			if u.Metadata.Name == name {
				return u, nil
			}
		}
	}
	return core.Unit{}, core.Errorf(core.CodeNotFound, "unit %q not found", name)
}

// Problems implements core.SpecStore.
func (s *Store) Problems(context.Context) []core.SpecProblem {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []core.SpecProblem
	for _, f := range s.files {
		if f.problem != nil {
			out = append(out, *f.problem)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out
}

// Check implements core.SpecStore.
func (s *Store) Check(_ context.Context, u core.Unit) error {
	s.loadMu.Lock()
	defer s.loadMu.Unlock()
	_, _, err := s.preparePut(withDefaults(u))
	return err
}

func withDefaults(u core.Unit) core.Unit {
	if u.APIVersion == "" {
		u.APIVersion = core.APIVersion
	}
	if u.Kind == "" {
		u.Kind = core.KindUnit
	}
	return u
}

// Put implements core.SpecStore.
func (s *Store) Put(_ context.Context, u core.Unit) error {
	u = withDefaults(u)
	s.loadMu.Lock()
	defer s.loadMu.Unlock()
	file, docs, err := s.preparePut(u)
	if err != nil {
		return err
	}
	if err := s.writeFile(file, docs); err != nil {
		return err
	}
	changes, err := s.reloadLocked()
	if err != nil {
		return err
	}
	s.emit(changes)
	return nil
}

// preparePut validates u and returns the file and documents to write.
// Callers hold loadMu.
func (s *Store) preparePut(u core.Unit) (string, []core.Unit, error) {
	// Every field error is reported at once: structural problems (name,
	// kind) do not hide the provider's (unknown or missing fields).
	sv := structural(u)
	if s.opts.Validator != nil && u.Spec.Provider != "" {
		s.mu.RLock()
		set := replaceUnit(s.allLocked(), u)
		s.mu.RUnlock()
		if err := s.opts.Validator.ValidateUnit(u, set); err != nil {
			var ve *core.ValidationError
			switch {
			case errors.As(err, &ve):
				sv.Fields = append(sv.Fields, ve.Fields...)
			case len(sv.Fields) == 0:
				return "", nil, err
			}
		}
	}
	if err := sv.Err(); err != nil {
		return "", nil, err
	}

	s.mu.RLock()
	file, idx := s.locateLocked(u.Metadata.Name)
	var docs []core.Unit
	if file != "" {
		if p := s.files[file].problem; p != nil {
			s.mu.RUnlock()
			return "", nil, core.Errorf(core.CodeConflict, "file %s currently fails to load; fix it before changing unit %q", file, u.Metadata.Name)
		}
		docs = append(docs, s.files[file].units...)
		if docs[idx].Spec.Provider != u.Spec.Provider {
			s.mu.RUnlock()
			return "", nil, core.Errorf(core.CodeInvalidArgument, "unit %q: provider cannot change (%s -> %s); delete and recreate it", u.Metadata.Name, docs[idx].Spec.Provider, u.Spec.Provider)
		}
		docs[idx] = u
	} else {
		file = u.Metadata.Name + ".yaml"
		if _, err := os.Stat(filepath.Join(s.opts.Dir, file)); err == nil {
			s.mu.RUnlock()
			return "", nil, core.Errorf(core.CodeConflict, "file %s already exists but does not define unit %q", file, u.Metadata.Name)
		}
		docs = []core.Unit{u}
	}
	s.mu.RUnlock()
	return file, docs, nil
}

// CheckDelete implements core.SpecStore.
func (s *Store) CheckDelete(_ context.Context, name string) error {
	s.loadMu.Lock()
	defer s.loadMu.Unlock()
	_, _, _, err := s.prepareDelete(name)
	return err
}

func (s *Store) prepareDelete(name string) (string, int, []core.Unit, error) {
	s.mu.RLock()
	file, idx := s.locateLocked(name)
	if file == "" {
		s.mu.RUnlock()
		return "", 0, nil, core.Errorf(core.CodeNotFound, "unit %q not found", name)
	}
	if p := s.files[file].problem; p != nil {
		s.mu.RUnlock()
		return "", 0, nil, core.Errorf(core.CodeConflict, "file %s currently fails to load; fix it before deleting unit %q", file, name)
	}
	docs := append([]core.Unit(nil), s.files[file].units...)
	set := s.allLocked()
	s.mu.RUnlock()
	for _, other := range set {
		for _, d := range other.Spec.DependsOn {
			if core.DependencyName(d) == name && other.Metadata.Name != name {
				return "", 0, nil, core.Errorf(core.CodeConflict, "unit %q is a dependency of %q", name, other.Metadata.Name).
					WithHint("remove it from depends_on of the dependent units first")
			}
		}
	}
	return file, idx, docs, nil
}

// Delete implements core.SpecStore.
func (s *Store) Delete(_ context.Context, name string) error {
	s.loadMu.Lock()
	defer s.loadMu.Unlock()
	file, idx, docs, err := s.prepareDelete(name)
	if err != nil {
		return err
	}
	docs = append(docs[:idx], docs[idx+1:]...)
	path := filepath.Join(s.opts.Dir, file)
	if len(docs) == 0 {
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("delete spec file %s: %w", file, err)
		}
		if err := fsutil.SyncDir(s.opts.Dir); err != nil {
			return err
		}
	} else if err := s.writeFile(file, docs); err != nil {
		return err
	}
	changes, err := s.reloadLocked()
	if err != nil {
		return err
	}
	s.emit(changes)
	return nil
}

func (s *Store) locateLocked(name string) (string, int) {
	for file, f := range s.files {
		for i, u := range f.units {
			if u.Metadata.Name == name {
				return file, i
			}
		}
	}
	return "", -1
}

func replaceUnit(set []core.Unit, u core.Unit) []core.Unit {
	out := make([]core.Unit, 0, len(set)+1)
	found := false
	for _, x := range set {
		if x.Metadata.Name == u.Metadata.Name {
			out = append(out, u)
			found = true
		} else {
			out = append(out, x)
		}
	}
	if !found {
		out = append(out, u)
	}
	return out
}

// writeFile atomically replaces file with the given documents.
func (s *Store) writeFile(file string, docs []core.Unit) error {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	for i := range docs {
		if err := enc.Encode(&docs[i]); err != nil {
			return fmt.Errorf("encode unit %q: %w", docs[i].Metadata.Name, err)
		}
	}
	if err := enc.Close(); err != nil {
		return fmt.Errorf("encode %s: %w", file, err)
	}
	return fsutil.AtomicWrite(filepath.Join(s.opts.Dir, file), buf.Bytes(), 0o640)
}

// --- loading ------------------------------------------------------------------

type parsed struct {
	units []core.Unit
	nodes []*yaml.Node // document content nodes, parallel to units
	errs  []core.FieldError
	// partial are the documents that decoded despite errors, so the
	// provider's checks can still report everything else at once.
	partial      []core.Unit
	partialNodes []*yaml.Node
}

// reloadLocked rereads the directory, validates, swaps in the result and
// returns the changes. Callers hold loadMu.
func (s *Store) reloadLocked() ([]core.SpecChange, error) {
	entries, err := os.ReadDir(s.opts.Dir)
	if err != nil {
		return nil, fmt.Errorf("read spec directory: %w", err)
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && relevant(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	s.mu.RLock()
	old := map[string]*fileState{}
	for k, v := range s.files {
		old[k] = v
	}
	s.mu.RUnlock()

	results := map[string]*parsed{}
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(s.opts.Dir, name))
		if err != nil {
			results[name] = &parsed{errs: []core.FieldError{{File: name, Message: fmt.Sprintf("read: %v", err)}}}
			continue
		}
		results[name] = parseFile(name, data)
	}

	accepted := map[string]bool{}
	for _, name := range names {
		accepted[name] = len(results[name].errs) == 0
	}
	semantic := map[string][]core.FieldError{}
	// Iterate to a fixpoint: rejecting a file reverts it to its previous
	// units, which may change the outcome for files validated against it.
	for iter := 0; iter <= len(names); iter++ {
		set, owner := s.candidateSet(names, results, accepted, old)
		changed := false
		for _, name := range names {
			if !accepted[name] {
				continue
			}
			errs := s.validateFile(name, results[name], set, owner)
			if len(errs) > 0 {
				accepted[name] = false
				semantic[name] = errs
				changed = true
			}
		}
		if !changed {
			break
		}
	}

	// Files that failed to parse still get the provider's checks on the
	// documents that decoded, so a hand edit sees all its problems at once.
	finalSet, _ := s.candidateSet(names, results, accepted, old)
	for _, name := range names {
		r := results[name]
		if len(r.errs) == 0 || s.opts.Validator == nil {
			continue
		}
		for i, u := range r.partial {
			err := s.opts.Validator.ValidateUnit(u, replaceUnit(append([]core.Unit(nil), finalSet...), u))
			var located []core.FieldError
			for _, fe := range MergeFieldErrors(nil, err) {
				located = append(located, locate(name, r.partialNodes[i], fe))
			}
			semantic[name] = MergeFieldErrors(semantic[name], &core.ValidationError{Fields: dedupe(r.errs, located)})
		}
	}

	now := s.opts.Clock.Now()
	next := map[string]*fileState{}
	for _, name := range names {
		r := results[name]
		if accepted[name] {
			next[name] = &fileState{units: r.units}
			continue
		}
		st := &fileState{}
		if prev, ok := old[name]; ok {
			st.units = prev.units
		}
		errs := append(append([]core.FieldError(nil), r.errs...), semantic[name]...)
		problem := &core.SpecProblem{File: name, Errors: errs, Time: now}
		if prev, ok := old[name]; ok && prev.problem != nil && reflect.DeepEqual(prev.problem.Errors, errs) {
			problem.Time = prev.problem.Time
		}
		st.problem = problem
		next[name] = st
	}

	changes := diff(old, next)
	s.mu.Lock()
	s.files = next
	s.mu.Unlock()
	return changes, nil
}

// candidateSet builds the unit set validation runs against and the owning
// file of every unit name (first file in name order wins).
func (s *Store) candidateSet(names []string, results map[string]*parsed, accepted map[string]bool, old map[string]*fileState) ([]core.Unit, map[string]string) {
	var set []core.Unit
	owner := map[string]string{}
	for _, name := range names {
		var units []core.Unit
		if accepted[name] {
			units = results[name].units
		} else if prev, ok := old[name]; ok {
			units = prev.units
		}
		for _, u := range units {
			if _, taken := owner[u.Metadata.Name]; taken {
				continue
			}
			owner[u.Metadata.Name] = name
			set = append(set, u)
		}
	}
	return set, owner
}

func (s *Store) validateFile(name string, r *parsed, set []core.Unit, owner map[string]string) []core.FieldError {
	var errs []core.FieldError
	seen := map[string]bool{}
	for i, u := range r.units {
		if seen[u.Metadata.Name] {
			errs = append(errs, locate(name, r.nodes[i], core.FieldError{Field: "metadata.name", Message: fmt.Sprintf("unit %q is defined twice in this file", u.Metadata.Name)}))
			continue
		}
		seen[u.Metadata.Name] = true
		if o := owner[u.Metadata.Name]; o != "" && o != name {
			errs = append(errs, locate(name, r.nodes[i], core.FieldError{Field: "metadata.name", Message: fmt.Sprintf("unit %q is already defined in %s", u.Metadata.Name, o)}))
			continue
		}
		if s.opts.Validator == nil {
			continue
		}
		if err := s.opts.Validator.ValidateUnit(u, set); err != nil {
			for _, fe := range fieldErrors(err) {
				errs = append(errs, locate(name, r.nodes[i], fe))
			}
		}
	}
	return errs
}

func fieldErrors(err error) []core.FieldError {
	var ve *core.ValidationError
	if errors.As(err, &ve) {
		return ve.Fields
	}
	return []core.FieldError{{Message: err.Error()}}
}

func diff(old, next map[string]*fileState) []core.SpecChange {
	before := map[string]core.Unit{}
	for _, f := range old {
		for _, u := range f.units {
			before[u.Metadata.Name] = u
		}
	}
	after := map[string]core.Unit{}
	for _, f := range next {
		for _, u := range f.units {
			after[u.Metadata.Name] = u
		}
	}
	var changes []core.SpecChange
	names := map[string]bool{}
	for n := range before {
		names[n] = true
	}
	for n := range after {
		names[n] = true
	}
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	for _, n := range sorted {
		b, hadB := before[n]
		a, hasA := after[n]
		switch {
		case !hadB && hasA:
			changes = append(changes, core.SpecChange{Kind: core.SpecAdded, Unit: a})
		case hadB && !hasA:
			changes = append(changes, core.SpecChange{Kind: core.SpecRemoved, Unit: b})
		case hadB && hasA && !reflect.DeepEqual(a, b):
			changes = append(changes, core.SpecChange{Kind: core.SpecUpdated, Unit: a})
		}
	}
	files := make([]string, 0, len(next))
	for f := range next {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		p := next[f].problem
		if p == nil {
			continue
		}
		if prev, ok := old[f]; ok && prev.problem != nil && reflect.DeepEqual(prev.problem.Errors, p.Errors) {
			continue
		}
		pc := *p
		changes = append(changes, core.SpecChange{Kind: core.SpecInvalid, Problem: &pc})
	}
	if !sameProblems(old, next) {
		changes = append(changes, core.SpecChange{Kind: core.SpecProblemsChanged, Problems: problemList(next)})
	}
	return changes
}

// problemList returns the problems of a file set sorted by file.
func problemList(files map[string]*fileState) []core.SpecProblem {
	out := []core.SpecProblem{}
	for _, f := range files {
		if f.problem != nil {
			out = append(out, *f.problem)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out
}

// sameProblems compares the failing files and their errors (not the
// time a problem was first seen).
func sameProblems(a, b map[string]*fileState) bool {
	pa, pb := problemList(a), problemList(b)
	if len(pa) != len(pb) {
		return false
	}
	for i := range pa {
		if pa[i].File != pb[i].File || !reflect.DeepEqual(pa[i].Errors, pb[i].Errors) {
			return false
		}
	}
	return true
}

var lineRe = regexp.MustCompile(`line (\d+): (.*)$`)

var (
	topKeys    = map[string]bool{"apiVersion": true, "kind": true, "metadata": true, "spec": true}
	metaKeys   = map[string]bool{"name": true, "title": true, "group": true, "tags": true}
	healthDurs = []string{"interval", "timeout", "start_period"}
)

// ParseDocuments parses YAML unit documents with the same structural
// checks as loading from units.d; errors carry the given name and lines.
func ParseDocuments(name string, data []byte) ([]core.Unit, []core.FieldError) {
	p := parseFile(name, data)
	return p.units, p.errs
}

func parseFile(name string, data []byte) *parsed {
	p := &parsed{}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if err == io.EOF {
			break
		}
		if err != nil {
			fe := core.FieldError{File: name, Message: err.Error()}
			if m := lineRe.FindStringSubmatch(err.Error()); m != nil {
				fe.Line, _ = strconv.Atoi(m[1])
				fe.Message = m[2]
			}
			p.errs = append(p.errs, fe)
			return p
		}
		if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
			continue
		}
		root := doc.Content[0]
		if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
			continue
		}
		u, errs, decoded := decodeUnit(name, root)
		if decoded {
			p.partial = append(p.partial, u)
			p.partialNodes = append(p.partialNodes, root)
		}
		if len(errs) > 0 {
			p.errs = append(p.errs, errs...)
			continue
		}
		p.units = append(p.units, u)
		p.nodes = append(p.nodes, root)
	}
	if len(p.errs) > 0 {
		p.units, p.nodes = nil, nil
	}
	return p
}

func decodeUnit(file string, root *yaml.Node) (core.Unit, []core.FieldError, bool) {
	var errs []core.FieldError
	add := func(n *yaml.Node, field, msg string) {
		fe := core.FieldError{File: file, Field: field, Message: msg}
		if n != nil {
			fe.Line = n.Line
		}
		errs = append(errs, fe)
	}
	if root.Kind != yaml.MappingNode {
		add(root, "", "a unit document must be a mapping")
		return core.Unit{}, errs, false
	}
	checkKeys(file, root, "", topKeys, &errs)
	if meta := child(root, "metadata"); meta != nil && meta.Kind == yaml.MappingNode {
		checkKeys(file, meta, "metadata", metaKeys, &errs)
	}
	spec := child(root, "spec")
	if spec != nil && spec.Kind == yaml.MappingNode {
		normalizeDependsOn(spec)
		if h := child(spec, "health"); h != nil && h.Kind == yaml.MappingNode {
			for _, k := range healthDurs {
				if v := child(h, k); v != nil {
					var d core.Duration
					if err := d.UnmarshalText([]byte(v.Value)); err != nil || v.Kind != yaml.ScalarNode {
						add(v, "spec.health."+k, fmt.Sprintf("invalid duration %q: use a value like 500ms, 3s or 1m", v.Value))
					}
				}
			}
		}
	}
	// Unknown keys and bad durations do not stop decoding: the remaining
	// checks still run, so every problem is reported at once.
	var u core.Unit
	if err := root.Decode(&u); err != nil {
		var te *yaml.TypeError
		if errors.As(err, &te) {
			for _, msg := range te.Errors {
				fe := core.FieldError{File: file, Message: msg}
				if m := lineRe.FindStringSubmatch(msg); m != nil {
					fe.Line, _ = strconv.Atoi(m[1])
					fe.Message = m[2]
				}
				errs = append(errs, fe)
			}
		} else {
			add(root, "", err.Error())
		}
		return core.Unit{}, errs, false
	}
	for _, fe := range structural(u).Fields {
		errs = append(errs, locate(file, root, fe))
	}
	return u, errs, true
}

// ParseRequest parses one unit document (an API request body). When the
// document decodes but has errors, the unit is returned too, so callers
// can add the provider's errors (see MergeFieldErrors).
func ParseRequest(name string, data []byte) (core.Unit, bool, []core.FieldError) {
	p := parseFile(name, data)
	if len(p.partial) == 1 && len(p.units) <= 1 {
		return p.partial[0], true, p.errs
	}
	return core.Unit{}, false, p.errs
}

// MergeFieldErrors appends the errors of extra whose field is not reported
// in base yet.
func MergeFieldErrors(base []core.FieldError, extra error) []core.FieldError {
	var ve *core.ValidationError
	if !errors.As(extra, &ve) {
		return base
	}
	seen := map[string]bool{}
	for _, f := range base {
		seen[f.Field] = true
	}
	for _, f := range ve.Fields {
		if !seen[f.Field] {
			seen[f.Field] = true
			base = append(base, f)
		}
	}
	return base
}

func checkKeys(file string, m *yaml.Node, prefix string, allowed map[string]bool, errs *[]core.FieldError) {
	known := make([]string, 0, len(allowed))
	for k := range allowed {
		known = append(known, k)
	}
	sort.Strings(known)
	for i := 0; i+1 < len(m.Content); i += 2 {
		k := m.Content[i]
		if !allowed[k.Value] {
			var v core.ValidationError
			v.AddUnknown(core.JoinField(prefix, k.Value), k.Value, known)
			fe := v.Fields[0]
			fe.File, fe.Line = file, k.Line
			*errs = append(*errs, fe)
		}
	}
}

// normalizeDependsOn accepts the short form "depends_on: [db]" by turning
// scalar entries into {unit: db}.
func normalizeDependsOn(spec *yaml.Node) {
	d := child(spec, "depends_on")
	if d == nil || d.Kind != yaml.SequenceNode {
		return
	}
	for i, item := range d.Content {
		if item.Kind == yaml.ScalarNode {
			d.Content[i] = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Line: item.Line, Column: item.Column, Content: []*yaml.Node{
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "unit", Line: item.Line, Column: item.Column},
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: item.Value, Line: item.Line, Column: item.Column},
			}}
		}
	}
}

func child(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// locate fills File and Line of fe from the document node by following the
// dotted field path as far as it exists.
func locate(file string, root *yaml.Node, fe core.FieldError) core.FieldError {
	fe.File = file
	if fe.Line > 0 || root == nil {
		return fe
	}
	n := root
	fe.Line = n.Line
	if fe.Field == "" {
		return fe
	}
	for _, seg := range strings.Split(fe.Field, ".") {
		var next *yaml.Node
		line := 0
		switch n.Kind {
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				if n.Content[i].Value == seg {
					next, line = n.Content[i+1], n.Content[i].Line
				}
			}
		case yaml.SequenceNode:
			if i, err := strconv.Atoi(seg); err == nil && i >= 0 && i < len(n.Content) {
				next = n.Content[i]
				line = next.Line
			}
		}
		if next == nil {
			break
		}
		n = next
		fe.Line = line
	}
	return fe
}

// structural checks what every unit needs regardless of provider.
func structural(u core.Unit) *core.ValidationError {
	v := &core.ValidationError{}
	if u.APIVersion != core.APIVersion {
		v.AddC("apiVersion", core.FieldConst, core.P("value", core.APIVersion), "must be %q", core.APIVersion)
	}
	if u.Kind != core.KindUnit {
		v.AddC("kind", core.FieldConst, core.P("value", core.KindUnit), "must be %q", core.KindUnit)
	}
	if u.Metadata.Name == "" {
		v.AddC("metadata.name", core.FieldRequired, nil, "required")
	} else if err := core.ValidateUnitName(u.Metadata.Name); err != nil {
		v.AddC("metadata.name", core.FieldInvalidName, core.P("value", u.Metadata.Name), "%s", core.AsError(err).Message)
	}
	if u.Spec.Provider == "" {
		v.AddC("spec.provider", core.FieldRequired, nil, "required")
	}
	return v
}

// dedupe drops from extra the fields already reported in base.
func dedupe(base, extra []core.FieldError) []core.FieldError {
	seen := map[string]bool{}
	for _, f := range base {
		seen[f.Field] = true
	}
	var out []core.FieldError
	for _, f := range extra {
		if !seen[f.Field] {
			out = append(out, f)
		}
	}
	return out
}
