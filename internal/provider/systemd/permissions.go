package systemd

import (
	"context"
	"os"
	"os/user"
	"strconv"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// The polkit actions systemd checks for the control methods (SPEC-0015
// 2.2): start, stop and restart are manage-units with the unit and the
// verb as details; the boot toggle changes unit files and reloads.
const (
	actionManageUnits     = "org.freedesktop.systemd1.manage-units"
	actionManageUnitFiles = "org.freedesktop.systemd1.manage-unit-files"
	actionReloadDaemon    = "org.freedesktop.systemd1.reload-daemon"
)

// noteNotPermitted is the capability note of a control the system does not
// allow the panel's account on a system unit (params.user).
const noteNotPermitted = "system_scope_not_permitted"

// permAnswer is one cached answer of Options.Authorize.
type permAnswer struct {
	ok bool
	at time.Time
}

// currentAccount is the name of the account the process runs as, or its
// uid when the name cannot be found.
func currentAccount() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return strconv.Itoa(os.Getuid())
}

// withPermissions withholds from a system unit's observation the controls
// the system does not allow the panel's account: they become unavailable
// with a note naming the account, so no button offers them. Root may do
// everything; otherwise polkit is asked (answers kept PermissionTTL).
// Systemd still decides when a control is actually sent.
func (p *Provider) withPermissions(ctx context.Context, u unitRef, o core.Observation) core.Observation {
	if u.Scope != ScopeSystem || o.ReasonCode == core.ReasonUnitNotFound || o.ProviderUnavailable {
		return o
	}
	for _, c := range p.notPermitted(ctx, u.Unit) {
		o.Unavailable = append(o.Unavailable, c)
		o.CapabilityNotes = append(o.CapabilityNotes, core.CapabilityNote{Capability: c, Code: noteNotPermitted,
			Params: map[string]string{"user": p.opts.Account}})
	}
	return o
}

// notPermitted returns the control capabilities the system does not allow
// the panel on a system unit.
func (p *Provider) notPermitted(ctx context.Context, unit string) []core.Capability {
	if p.opts.Euid() == 0 {
		return nil
	}
	var out []core.Capability
	for _, c := range []struct {
		capability core.Capability
		verb       string
	}{{core.CapStart, "start"}, {core.CapStop, "stop"}, {core.CapRestart, "restart"}} {
		if !p.permitted(ctx, actionManageUnits, map[string]string{"unit": unit, "verb": c.verb}) {
			out = append(out, c.capability)
		}
	}
	if !p.permitted(ctx, actionManageUnitFiles, nil) || !p.permitted(ctx, actionReloadDaemon, nil) {
		out = append(out, core.CapSetBoot)
	}
	return out
}

// permitted asks Authorize, or answers from the cache while the last
// answer is younger than PermissionTTL. polkit unreachable or too slow
// counts as no.
func (p *Provider) permitted(ctx context.Context, action string, details map[string]string) bool {
	key := action + "\x00" + details["unit"] + "\x00" + details["verb"]
	now := p.opts.Clock.Now()
	p.permMu.Lock()
	a, ok := p.perms[key]
	p.permMu.Unlock()
	if ok && now.Sub(a.at) < p.opts.PermissionTTL {
		return a.ok
	}
	allowed, err := p.opts.Authorize(ctx, action, details)
	if err != nil {
		if ctx.Err() != nil {
			return false // not an answer; ask again next time
		}
		p.log.Debug("polkit could not be asked; counting it as not allowed", "action", action, "unit", details["unit"], "err", err)
		allowed = false
	}
	p.permMu.Lock()
	defer p.permMu.Unlock()
	for k, old := range p.perms {
		if now.Sub(old.at) >= p.opts.PermissionTTL {
			delete(p.perms, k)
		}
	}
	p.perms[key] = permAnswer{ok: allowed, at: now}
	return allowed
}
