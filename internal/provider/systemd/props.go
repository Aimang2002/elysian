package systemd

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"

	"github.com/Aimang2002/operations/internal/core"
)

// props are the unit properties the provider reads (spec 3.1).
type props struct {
	Description   string
	LoadState     string
	ActiveState   string
	SubState      string
	UnitFileState string
	FragmentPath  string

	Result         string
	MainPID        uint32
	StartUsec      uint64 // ExecMainStartTimestamp
	ExitUsec       uint64 // ExecMainExitTimestamp
	ExecMainCode   int32  // CLD_EXITED (1), CLD_KILLED (2), CLD_DUMPED (3)
	ExecMainStatus int32
	NRestarts      uint32
	ControlGroup   string
	Restart        string
	ExecStart      string // the first command line, for display
}

// execCommand is one entry of the ExecStart property, a(sasbttttuii).
type execCommand struct {
	Path         string
	Args         []string
	IgnoreErrors bool
	StartRT      uint64
	StartMono    uint64
	ExitRT       uint64
	ExitMono     uint64
	PID          uint32
	Code         int32
	Status       int32
}

// maxExecStart bounds the command line kept for display.
const maxExecStart = 512

func vstr(m map[string]dbus.Variant, k string) string {
	s, _ := m[k].Value().(string)
	return s
}

func vuint(m map[string]dbus.Variant, k string) uint64 {
	switch x := m[k].Value().(type) {
	case uint32:
		return uint64(x)
	case uint64:
		return x
	case int32:
		if x >= 0 {
			return uint64(x)
		}
	case int64:
		if x >= 0 {
			return uint64(x)
		}
	}
	return 0
}

func vint(m map[string]dbus.Variant, k string) int32 {
	switch x := m[k].Value().(type) {
	case int32:
		return x
	case int64:
		return int32(x)
	case uint32:
		return int32(x)
	}
	return 0
}

// unitPath returns the unit's object path. It asks GetUnit first, which
// does not load anything; only a unit systemd has unloaded (it does so
// for inactive units nobody references, and for units without a unit
// file) is loaded with LoadUnit. Loading makes systemd send UnitNew and
// PropertiesChanged and, once it unloads the unit again, UnitRemoved; the
// watcher knows those are not changes.
func (b *bus) unitPath(ctx context.Context, name string) (dbus.ObjectPath, error) {
	c, err := b.call(ctx, managerPath, mGetUnit, name)
	if errors.Is(err, errNoSuchUnit) {
		return b.loadUnit(ctx, name)
	}
	if err != nil {
		return "", err
	}
	var path dbus.ObjectPath
	if err := c.Store(&path); err != nil {
		return "", fmt.Errorf("GetUnit: unexpected reply: %w", err)
	}
	return path, nil
}

// loadUnit returns the unit's object path, loading the unit.
func (b *bus) loadUnit(ctx context.Context, name string) (dbus.ObjectPath, error) {
	c, err := b.call(ctx, managerPath, mLoadUnit, name)
	if err != nil {
		return "", err
	}
	var path dbus.ObjectPath
	if err := c.Store(&path); err != nil {
		return "", fmt.Errorf("LoadUnit: unexpected reply: %w", err)
	}
	return path, nil
}

func (b *bus) getAll(ctx context.Context, path dbus.ObjectPath, iface string) (map[string]dbus.Variant, error) {
	c, err := b.call(ctx, path, mGetAll, iface)
	if err != nil {
		return nil, err
	}
	m := map[string]dbus.Variant{}
	if err := c.Store(&m); err != nil {
		return nil, fmt.Errorf("GetAll %s: unexpected reply: %w", iface, err)
	}
	return m, nil
}

func (b *bus) getProp(ctx context.Context, path dbus.ObjectPath, iface, name string) (dbus.Variant, error) {
	c, err := b.call(ctx, path, mGet, iface, name)
	if err != nil {
		return dbus.Variant{}, err
	}
	var v dbus.Variant
	if err := c.Store(&v); err != nil {
		return dbus.Variant{}, fmt.Errorf("Get %s.%s: unexpected reply: %w", iface, name, err)
	}
	return v, nil
}

// unitProps loads a unit and reads its properties. A unit without a unit
// file comes back with LoadState not-found and nothing else.
func (b *bus) unitProps(ctx context.Context, name string) (dbus.ObjectPath, props, error) {
	path, err := b.unitPath(ctx, name)
	if err != nil {
		return "", props{}, err
	}
	p, err := b.propsAt(ctx, path)
	return path, p, err
}

// propsAt reads the properties of a unit object.
func (b *bus) propsAt(ctx context.Context, path dbus.ObjectPath) (props, error) {
	u, err := b.getAll(ctx, path, ifaceUnit)
	if err != nil {
		return props{}, err
	}
	p := props{Description: vstr(u, "Description"), LoadState: vstr(u, "LoadState"), ActiveState: vstr(u, "ActiveState"),
		SubState: vstr(u, "SubState"), UnitFileState: vstr(u, "UnitFileState"), FragmentPath: vstr(u, "FragmentPath")}
	if p.LoadState == "not-found" {
		return p, nil
	}
	s, err := b.getAll(ctx, path, ifaceService)
	if err != nil {
		return p, err
	}
	p.Result = vstr(s, "Result")
	p.MainPID = uint32(vuint(s, "MainPID"))
	p.StartUsec = vuint(s, "ExecMainStartTimestamp")
	p.ExitUsec = vuint(s, "ExecMainExitTimestamp")
	p.ExecMainCode = vint(s, "ExecMainCode")
	p.ExecMainStatus = vint(s, "ExecMainStatus")
	p.NRestarts = uint32(vuint(s, "NRestarts"))
	p.ControlGroup = vstr(s, "ControlGroup")
	p.Restart = vstr(s, "Restart")
	if v, ok := s["ExecStart"]; ok {
		var cmds []execCommand
		if err := v.Store(&cmds); err == nil && len(cmds) > 0 {
			args := cmds[0].Args
			if len(args) == 0 {
				args = []string{cmds[0].Path}
			}
			line := strings.Join(args, " ")
			if len(line) > maxExecStart {
				line = line[:maxExecStart] + "…"
			}
			p.ExecStart = line
		}
	}
	return p, nil
}

// usecTime converts a systemd usec timestamp (0 = never).
func usecTime(us uint64) time.Time {
	if us == 0 {
		return time.Time{}
	}
	return time.UnixMicro(int64(us))
}

// bootEnabled reports whether a UnitFileState starts the unit at boot.
func bootEnabled(state string) bool {
	return state == "enabled" || state == "enabled-runtime"
}

// controlCaps are what a system unit never has, and what a missing or
// unreachable unit cannot do now.
var controlCaps = []core.Capability{core.CapStart, core.CapStop, core.CapRestart, core.CapSetBoot}

// mapProps turns properties into an observation (spec 3.1 table).
func mapProps(id core.UnitID, ref unitRef, p props, now time.Time) core.Observation {
	o := core.Observation{ID: id, ObservedAt: now, Restarts: int(p.NRestarts)}
	if p.LoadState == "not-found" {
		o.Phase = core.PhaseUnknown
		o.Message = "unit " + ref.Unit + " does not exist"
		o.ReasonCode = core.ReasonUnitNotFound
		o.ReasonParams = map[string]string{"scope": ref.Scope, "unit": ref.Unit}
		o.Unavailable = append(append([]core.Capability{}, controlCaps...), core.CapLogs, core.CapStats)
		o.Attributes = map[string]string{"scope": ref.Scope, "unit": ref.Unit}
		return o
	}
	exit := func() *core.ExitInfo {
		code := int(p.ExecMainStatus)
		e := &core.ExitInfo{Reason: core.ExitCode, Code: &code, At: usecTime(p.ExitUsec)}
		if p.ExecMainCode == 2 || p.ExecMainCode == 3 {
			e = &core.ExitInfo{Reason: core.ExitSignaled, Signal: unix.SignalName(unix.Signal(p.ExecMainStatus)), At: usecTime(p.ExitUsec)}
			if e.Signal == "" {
				e.Signal = strconv.Itoa(int(p.ExecMainStatus))
			}
		}
		return e
	}
	switch p.ActiveState {
	case "active":
		o.Phase = core.PhaseRunning
		o.PID = int(p.MainPID)
		o.StartedAt = usecTime(p.StartUsec)
	case "reloading":
		o.Phase = core.PhaseStarting
		o.PID = int(p.MainPID)
		o.StartedAt = usecTime(p.StartUsec)
	case "activating":
		o.Phase = core.PhaseStarting
		if p.SubState == "auto-restart" {
			// Waiting for systemd's own Restart= to start it again.
			o.Phase = core.PhaseBackoff
			o.Exit = exit()
		}
	case "deactivating":
		o.Phase = core.PhaseStopping
		o.PID = int(p.MainPID)
	case "inactive":
		if p.Result == "" || p.Result == "success" {
			o.Phase = core.PhaseStopped
		} else {
			o.Phase = core.PhaseFailed
			o.Exit = exit()
		}
	case "failed":
		o.Phase = core.PhaseFailed
		o.Exit = exit()
	default:
		o.Phase = core.PhaseUnknown
		o.Message = "unknown unit state " + p.ActiveState
	}
	o.BootSetting = &core.BootSetting{Kind: "unit_file_state", Value: p.UnitFileState, Enabled: bootEnabled(p.UnitFileState),
		OnValue: "enabled", OffValue: "disabled"}
	if ref.Scope == ScopeSystem {
		for _, c := range controlCaps {
			o.CapabilityNotes = append(o.CapabilityNotes, core.CapabilityNote{Capability: c, Code: "system_scope_read_only"})
		}
	}
	o.Attributes = attributes(ref, p)
	return o
}

// attributes are the display-only facts: what the detail card and the
// inbox show (spec 3.1).
func attributes(ref unitRef, p props) map[string]string {
	a := map[string]string{
		"scope":           ref.Scope,
		"unit":            ref.Unit,
		"description":     p.Description,
		"fragment_path":   p.FragmentPath,
		"exec_start":      p.ExecStart,
		"restart":         p.Restart,
		"unit_file_state": p.UnitFileState,
		"n_restarts":      strconv.FormatUint(uint64(p.NRestarts), 10),
		"state":           p.ActiveState + " (" + p.SubState + ")",
	}
	if p.SubState == "" {
		a["state"] = p.ActiveState
	}
	for k, v := range a {
		if v == "" {
			delete(a, k)
		}
	}
	return a
}

// unavailableObs is the observation of a unit whose manager cannot be
// asked: unknown, provider unavailable, with the cause.
func unavailableObs(id core.UnitID, ref unitRef, now time.Time, err error) core.Observation {
	cause, detail := causeOther, err.Error()
	if ue, ok := err.(*unavailableError); ok {
		cause, detail = ue.cause, ue.detail
	}
	return core.Observation{ID: id, Phase: core.PhaseUnknown, ObservedAt: now, ProviderUnavailable: true,
		Message:      "systemd (" + ref.Scope + ") unavailable: " + detail,
		ReasonCode:   core.ReasonSystemdUnavailable,
		ReasonParams: map[string]string{"scope": ref.Scope, "cause": cause, "detail": detail},
		Unavailable:  append(append([]core.Capability{}, controlCaps...), core.CapStats)}
}
