package process

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/procfs"
)

// Type is the process type.
type Type string

// Process types.
const (
	TypeDaemon  Type = "daemon"
	TypeOneshot Type = "oneshot"
)

// RestartPolicy decides whether an exited instance is restarted.
type RestartPolicy string

// Restart policies.
const (
	RestartAlways    RestartPolicy = "always"
	RestartOnFailure RestartPolicy = "on-failure"
	RestartNever     RestartPolicy = "never"
)

// Spec is the decoded "process" section of a unit spec, with defaults
// applied.
type Spec struct {
	Type    Type
	Command []string
	// Cwd is absolute; empty means the manager's home directory.
	Cwd     string
	Runtime map[string]any
	Env     map[string]string
	EnvFile string
	Runner  string
	Restart RestartSpec
	Stop    StopSpec
	Logs    LogSpec
}

// RestartSpec configures automatic restarts with exponential backoff.
type RestartSpec struct {
	Policy RestartPolicy
	// Delay is the first backoff delay; it doubles up to MaxDelay.
	Delay    time.Duration
	MaxDelay time.Duration
	// StableAfter resets the backoff when an instance ran at least this
	// long before exiting.
	StableAfter time.Duration
}

// StopSpec configures stopping.
type StopSpec struct {
	Signal  syscall.Signal
	Timeout time.Duration
	// KillTree signals the whole process group instead of the main
	// process only.
	KillTree bool
}

// LogSpec configures log rotation.
type LogSpec struct {
	MaxSize int64
	Keep    int
}

// Defaults.
const (
	defaultDelay       = time.Second
	defaultMaxDelay    = 60 * time.Second
	defaultStableAfter = 60 * time.Second
	defaultStopTimeout = 10 * time.Second
	defaultLogMaxSize  = 20 << 20
	defaultLogKeep     = 5
	defaultRunner      = "native"
)

// decoder walks a generic YAML map and records errors with field paths.
type decoder struct {
	m    map[string]any
	path string
	v    *core.ValidationError
	used map[string]bool
	// known adds names valid at this level that this decoder does not
	// read itself (for unknown-field suggestions).
	known []string
}

func newDecoder(m map[string]any, path string, v *core.ValidationError) *decoder {
	return &decoder{m: m, path: path, v: v, used: map[string]bool{}}
}

func (d *decoder) field(k string) string { return core.JoinField(d.path, k) }

func (d *decoder) get(k string) (any, bool) {
	d.used[k] = true
	v, ok := d.m[k]
	return v, ok && v != nil
}

func (d *decoder) str(k, def string) string {
	v, ok := d.get(k)
	if !ok {
		return def
	}
	switch x := v.(type) {
	case string:
		return x
	case int, int64, float64, bool:
		return fmt.Sprint(x)
	}
	d.v.AddC(d.field(k), core.FieldType, core.P("expected", "string"), "must be a string")
	return def
}

func (d *decoder) strList(k string) []string {
	v, ok := d.get(k)
	if !ok {
		return nil
	}
	list, isList := v.([]any)
	if !isList {
		d.v.AddC(d.field(k), core.FieldType, core.P("expected", "string_list"), "must be a list of strings")
		return nil
	}
	out := make([]string, 0, len(list))
	for i, item := range list {
		switch x := item.(type) {
		case string:
			out = append(out, x)
		case int, int64, float64, bool:
			out = append(out, fmt.Sprint(x))
		default:
			d.v.AddC(d.field(k)+"."+strconv.Itoa(i), core.FieldType, core.P("expected", "string"), "must be a string")
		}
	}
	return out
}

func (d *decoder) strMap(k string) map[string]string {
	v, ok := d.get(k)
	if !ok {
		return nil
	}
	m, isMap := v.(map[string]any)
	if !isMap {
		d.v.AddC(d.field(k), core.FieldType, core.P("expected", "map"), "must be a mapping of names to values")
		return nil
	}
	out := make(map[string]string, len(m))
	for name, val := range m {
		switch x := val.(type) {
		case string:
			out[name] = x
		case int, int64, float64, bool:
			out[name] = fmt.Sprint(x)
		case nil:
			out[name] = ""
		default:
			d.v.AddC(d.field(k)+"."+name, core.FieldType, core.P("expected", "scalar"), "must be a scalar value")
		}
	}
	return out
}

func (d *decoder) dur(k string, def time.Duration) time.Duration {
	v, ok := d.get(k)
	if !ok {
		return def
	}
	s, isStr := v.(string)
	if !isStr {
		d.v.AddC(d.field(k), core.FieldType, core.P("expected", "duration"), "must be a duration like 500ms, 3s or 1m")
		return def
	}
	x, err := time.ParseDuration(s)
	if err != nil || x < 0 {
		d.v.AddC(d.field(k), core.FieldType, core.P("expected", "duration", "value", s), "invalid duration %q: use a value like 500ms, 3s or 1m", s)
		return def
	}
	return x
}

func (d *decoder) intv(k string, def int) int {
	v, ok := d.get(k)
	if !ok {
		return def
	}
	x, isInt := v.(int)
	if !isInt {
		d.v.AddC(d.field(k), core.FieldType, core.P("expected", "integer"), "must be an integer")
		return def
	}
	return x
}

func (d *decoder) boolv(k string, def bool) bool {
	v, ok := d.get(k)
	if !ok {
		return def
	}
	b, isBool := v.(bool)
	if !isBool {
		d.v.AddC(d.field(k), core.FieldType, core.P("expected", "boolean"), "must be true or false")
		return def
	}
	return b
}

func (d *decoder) size(k string, def int64) int64 {
	v, ok := d.get(k)
	if !ok {
		return def
	}
	switch x := v.(type) {
	case int:
		return int64(x)
	case string:
		n, err := ParseSize(x)
		if err != nil {
			d.v.AddC(d.field(k), core.FieldType, core.P("expected", "size", "value", x), "%v", err)
			return def
		}
		return n
	}
	d.v.AddC(d.field(k), core.FieldType, core.P("expected", "size"), "must be a size like 512KB, 20MB or 1GB")
	return def
}

func (d *decoder) sub(k string) *decoder {
	v, ok := d.get(k)
	if !ok {
		return newDecoder(map[string]any{}, d.field(k), d.v)
	}
	m, isMap := v.(map[string]any)
	if !isMap {
		d.v.AddC(d.field(k), core.FieldType, core.P("expected", "mapping"), "must be a mapping")
		return newDecoder(map[string]any{}, d.field(k), d.v)
	}
	return newDecoder(m, d.field(k), d.v)
}

// rawMap returns a nested mapping as is.
func (d *decoder) rawMap(k string) map[string]any {
	v, ok := d.get(k)
	if !ok {
		return nil
	}
	m, isMap := v.(map[string]any)
	if !isMap {
		d.v.AddC(d.field(k), core.FieldType, core.P("expected", "mapping"), "must be a mapping")
		return nil
	}
	return m
}

// finish reports keys that were never read.
func (d *decoder) finish() {
	keys := make([]string, 0, len(d.m))
	for k := range d.m {
		if !d.used[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	known := append([]string(nil), d.known...)
	for k := range d.used {
		known = append(known, k)
	}
	sort.Strings(known)
	for _, k := range keys {
		d.v.AddUnknown(d.field(k), k, known)
	}
}

// ParseSize parses "20MB", "512KB", "1GB", "100B" or a plain byte count.
// Units are binary (1KB = 1024 bytes); KiB/MiB/GiB are accepted too.
func ParseSize(s string) (int64, error) {
	t := strings.ToUpper(strings.TrimSpace(s))
	mult := int64(1)
	for _, u := range []struct {
		suffix string
		mult   int64
	}{{"GIB", 1 << 30}, {"MIB", 1 << 20}, {"KIB", 1 << 10}, {"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10}, {"G", 1 << 30}, {"M", 1 << 20}, {"K", 1 << 10}, {"B", 1}} {
		if strings.HasSuffix(t, u.suffix) {
			t, mult = strings.TrimSpace(strings.TrimSuffix(t, u.suffix)), u.mult
			break
		}
	}
	n, err := strconv.ParseInt(t, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid size %q: use a value like 512KB, 20MB or 1GB", s)
	}
	return n * mult, nil
}

// decodeSpec decodes and validates the provider's part of a unit spec.
// Field paths are relative to "spec".
func decodeSpec(raw core.RawSpec) (Spec, *core.ValidationError) {
	v := &core.ValidationError{}
	top := newDecoder(raw.Config, "", v)
	top.known = core.GenericSpecKeys()
	if _, ok := raw.Config["process"]; !ok {
		v.AddC("process", core.FieldRequired, nil, "required: the process section describes the command to run")
	}
	d := top.sub("process")
	top.finish()

	var s Spec
	s.Type = Type(d.str("type", string(TypeDaemon)))
	if s.Type != TypeDaemon && s.Type != TypeOneshot {
		v.AddC(d.field("type"), core.FieldOneOf, core.P("values", "daemon, oneshot"), "must be daemon or oneshot")
	}
	s.Command = d.strList("command")
	if len(s.Command) == 0 && !hasField(v, d.field("command")) {
		v.AddC(d.field("command"), core.FieldRequired, nil, "required: a non-empty list, for example [python, app.py]")
	} else if len(s.Command) > 0 && s.Command[0] == "" {
		v.AddC(d.field("command")+".0", core.FieldEmpty, nil, "must not be empty")
	}
	s.Cwd = d.str("cwd", "")
	if s.Cwd != "" && !filepath.IsAbs(s.Cwd) {
		v.AddC(d.field("cwd"), core.FieldAbsolutePath, nil, "must be an absolute path")
	}
	s.Env = d.strMap("env")
	for name := range s.Env {
		if name == "" || strings.ContainsAny(name, "=\x00") {
			v.AddC(d.field("env")+"."+name, core.FieldInvalidName, core.P("value", name), "invalid variable name")
		}
	}
	s.EnvFile = d.str("env_file", "")
	s.Runner = d.str("runner", defaultRunner)
	s.Runtime = d.rawMap("runtime")
	if s.Runtime != nil {
		if t, ok := s.Runtime["type"].(string); !ok || t == "" {
			v.AddC(d.field("runtime.type"), core.FieldRequired, nil, "required")
		}
	}

	rd := d.sub("restart")
	defPolicy := RestartOnFailure
	if s.Type == TypeOneshot {
		defPolicy = RestartNever
	}
	s.Restart.Policy = RestartPolicy(rd.str("policy", string(defPolicy)))
	switch s.Restart.Policy {
	case RestartAlways, RestartOnFailure, RestartNever:
	default:
		v.AddC(rd.field("policy"), core.FieldOneOf, core.P("values", "always, on-failure, never"), "must be always, on-failure or never")
	}
	s.Restart.Delay = rd.dur("delay", defaultDelay)
	s.Restart.MaxDelay = rd.dur("max_delay", defaultMaxDelay)
	s.Restart.StableAfter = rd.dur("stable_after", defaultStableAfter)
	if s.Restart.Delay <= 0 {
		v.AddC(rd.field("delay"), core.FieldMin, core.P("min", ">0"), "must be greater than zero")
	}
	if s.Restart.MaxDelay < s.Restart.Delay {
		v.AddC(rd.field("max_delay"), core.FieldNotLess, core.P("other", "delay"), "must not be smaller than delay")
	}
	rd.finish()

	sd := d.sub("stop")
	sigName := sd.str("signal", "TERM")
	sig, err := procfs.ParseSignal(sigName)
	if err != nil {
		v.AddC(sd.field("signal"), core.FieldInvalid, core.P("value", sigName), "%v", err)
		sig = syscall.SIGTERM
	}
	s.Stop.Signal = sig
	s.Stop.Timeout = sd.dur("timeout", defaultStopTimeout)
	s.Stop.KillTree = sd.boolv("kill_tree", true)
	sd.finish()

	ld := d.sub("logs")
	s.Logs.MaxSize = ld.size("max_size", defaultLogMaxSize)
	s.Logs.Keep = ld.intv("keep", defaultLogKeep)
	if s.Logs.MaxSize < 1024 {
		v.AddC(ld.field("max_size"), core.FieldMin, core.P("min", "1KB"), "must be at least 1KB")
	}
	if s.Logs.Keep < 0 || s.Logs.Keep > 100 {
		v.AddC(ld.field("keep"), core.FieldRange, core.P("min", "0", "max", "100"), "must be between 0 and 100")
	}
	ld.finish()
	d.finish()
	return s, v
}

func hasField(v *core.ValidationError, field string) bool {
	for _, f := range v.Fields {
		if f.Field == field {
			return true
		}
	}
	return false
}
