package systemd

import (
	"context"
	"errors"
	"path/filepath"
	"sort"
	"strings"

	"github.com/godbus/dbus/v5"

	"github.com/Aimang2002/operations/internal/core"
)

// unitFile is one entry of ListUnitFilesByPatterns, a(ss).
type unitFile struct {
	Path  string
	State string
}

// unitStatus is one entry of ListUnitsByPatterns, a(ssssssouso).
type unitStatus struct {
	Name        string
	Description string
	LoadState   string
	ActiveState string
	SubState    string
	Following   string
	Path        dbus.ObjectPath
	JobID       uint32
	JobType     string
	JobPath     dbus.ObjectPath
}

func (u *userBus) listUnitFiles(ctx context.Context, patterns []string) ([]unitFile, error) {
	c, err := u.call(ctx, managerPath, mListUnitFiles, []string{}, patterns)
	if err != nil {
		return nil, err
	}
	var out []unitFile
	if err := c.Store(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func (b *bus) listUnits(ctx context.Context, patterns []string) ([]unitStatus, error) {
	c, err := b.call(ctx, managerPath, mListUnits, []string{}, patterns)
	if err != nil {
		return nil, err
	}
	var out []unitStatus
	if err := c.Store(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// inDir reports whether path is inside dir.
func inDir(path, dir string) bool {
	if dir == "" || path == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)
}

// Discover implements core.Discoverer: the user's own service units, the
// ones whose unit file is in Options.UserUnitDir (units shipped with the
// system, such as dbus or gnome-*, are not listed), without templates and
// without the panel's own unit. Loaded instances of the user's templates
// are listed too. System units are never discovered (spec 3.1). It only
// lists and reads; nothing is started, stopped or changed.
func (p *Provider) Discover(ctx context.Context) ([]core.Discovered, error) {
	files, err := p.user.listUnitFiles(ctx, []string{"*.service"})
	if err != nil {
		return nil, discoverError(err)
	}
	candidates := map[string]bool{}
	templates := map[string]bool{}
	for _, f := range files {
		if !inDir(f.Path, p.opts.UserUnitDir) {
			continue
		}
		name := filepath.Base(f.Path)
		if isTemplate(name) {
			templates[strings.TrimSuffix(name, "@.service")] = true
			continue
		}
		if validUnitName(name) {
			candidates[name] = true
		}
	}
	if len(templates) > 0 {
		loaded, err := p.user.listUnits(ctx, []string{"*@*.service"})
		if err != nil {
			return nil, discoverError(err)
		}
		for _, l := range loaded {
			prefix, _, _ := strings.Cut(l.Name, "@")
			if templates[prefix] && validUnitName(l.Name) {
				candidates[l.Name] = true
			}
		}
	}
	if p.self.Scope == ScopeUser {
		delete(candidates, p.self.Unit)
	}
	names := make([]string, 0, len(candidates))
	for n := range candidates {
		names = append(names, n)
	}
	sort.Strings(names)
	now := p.opts.Clock.Now()
	out := make([]core.Discovered, 0, len(names))
	paths := make(map[dbus.ObjectPath]string, len(names))
	for _, name := range names {
		path, pr, err := p.user.unitProps(ctx, name)
		if err != nil {
			var ue *unavailableError
			if errors.As(err, &ue) {
				return nil, discoverError(err)
			}
			continue // gone while we looked
		}
		if pr.LoadState != "loaded" || !inDir(pr.FragmentPath, p.opts.UserUnitDir) {
			continue
		}
		ref := unitRef{Scope: ScopeUser, Unit: name}
		o := mapProps(core.UnitID{}, ref, pr, now)
		attrs := map[string]string{}
		for _, k := range []string{"scope", "unit_file_state", "restart", "exec_start", "state"} {
			if v := o.Attributes[k]; v != "" {
				attrs[k] = v
			}
		}
		paths[path] = name
		out = append(out, core.Discovered{
			Provider: Kind, Name: name, Title: pr.Description,
			Ref:   map[string]any{"scope": ScopeUser, "unit": name},
			Phase: o.Phase,
			// Adopting keeps the unit's own boot setting: enabled follows
			// UnitFileState, so nothing is changed (spec 3.1).
			Suggested:     map[string]any{"enabled": bootEnabled(pr.UnitFileState), Kind: map[string]any{"scope": ScopeUser, "unit": name}},
			SuggestedName: suggestName(name), Attributes: attrs,
		})
	}
	p.markDiscovered(paths)
	return out, nil
}

// discoverError gives a bus failure the reason code unit status uses.
func discoverError(err error) error {
	var ue *unavailableError
	if errors.As(err, &ue) {
		return &core.ReasonError{Code: core.ReasonSystemdUnavailable, Params: map[string]string{"scope": ue.scope, "cause": ue.cause, "detail": ue.detail}, Err: err}
	}
	return err
}

// Templates implements core.Templater: adopting an existing unit by name,
// which is also how system units are added (they are never discovered).
func (p *Provider) Templates() []core.Template {
	return []core.Template{{
		ID: "existing-unit", Title: "纳管已有 systemd 服务",
		Description: "填写已有单元的名字（以 .service 结尾）。用户级单元可以启停、改开机自启；系统级单元只观测。纳管不会修改单元。",
		Unit: map[string]any{
			"apiVersion": core.APIVersion, "kind": core.KindUnit,
			"metadata": map[string]any{"name": ""},
			"spec":     map[string]any{"provider": Kind, "enabled": false, Kind: map[string]any{"scope": ScopeUser, "unit": ""}},
		},
		Placeholders: map[string]string{"spec.systemd.unit": "bticket-monitor.service", "metadata.name": "bticket-monitor"},
	}}
}
