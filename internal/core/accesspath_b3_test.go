package core

import (
	"slices"
	"testing"
)

// TestAccessPathSpecChanges (SPEC-0013 B3): the fields that could take
// the access path away are listed; the others are free; units that are
// not an access path have no frozen fields.
func TestAccessPathSpecChanges(t *testing.T) {
	base := func() Unit {
		return Unit{Metadata: Metadata{Name: "frpc", Title: "a"}, Spec: Spec{Provider: "systemd", Enabled: true, AccessPath: true,
			Config: map[string]any{"systemd": map[string]any{"scope": "user", "unit": "frpc.service"}}}}
	}
	cases := map[string]struct {
		mod  func(*Unit)
		want []string
	}{
		"title, group, tags, links, health": {func(u *Unit) {
			u.Metadata.Title, u.Metadata.Group, u.Metadata.Tags = "b", "net", []string{"x"}
			u.Spec.Links = []Link{{URL: "http://127.0.0.1:7400"}}
			u.Spec.Health = &HealthSpec{Type: "tcp"}
			u.Spec.AccessCheck = &AccessCheck{HTTP: "http://127.0.0.1:7400/api/status", Expect: "frp_all_running"}
		}, nil},
		"same section from JSON": {func(u *Unit) {
			u.Spec.Config = map[string]any{"systemd": map[string]any{"unit": "frpc.service", "scope": "user"}}
		}, nil},
		"unit":        {func(u *Unit) { u.Spec.Config["systemd"].(map[string]any)["unit"] = "x.service" }, []string{"spec.systemd"}},
		"enabled":     {func(u *Unit) { u.Spec.Enabled = false }, []string{"spec.enabled"}},
		"mark":        {func(u *Unit) { u.Spec.AccessPath = false }, []string{"spec.access_path"}},
		"provider":    {func(u *Unit) { u.Spec.Provider = "docker" }, []string{"spec.provider"}},
		"new section": {func(u *Unit) { u.Spec.Config["docker"] = map[string]any{"container": "x"} }, []string{"spec.docker"}},
	}
	for name, c := range cases {
		after := base()
		after.Spec.Config = map[string]any{"systemd": map[string]any{"scope": "user", "unit": "frpc.service"}}
		c.mod(&after)
		if got := AccessPathSpecChanges(base(), after); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	plain := base()
	plain.Spec.AccessPath = false
	changed := plain
	changed.Spec.Enabled = false
	if got := AccessPathSpecChanges(plain, changed); got != nil {
		t.Fatalf("ordinary unit: %v", got)
	}
}
