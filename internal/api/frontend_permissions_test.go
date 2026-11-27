package api_test

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Aimang2002/operations/internal/core"
)

// The token form lists the vocabulary and the templates itself
// (web/src/api/permissions.ts) so that it can render them without an extra
// request. This test keeps that copy identical to the server's
// (internal/core), which is what the policy decides with: a permission
// added, removed or regranted on one side fails here instead of showing a
// form that grants something else than it says.
func TestFrontendPermissions(t *testing.T) {
	data, err := os.ReadFile("../../web/src/api/permissions.ts")
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)

	// A const array of quoted permission names, for example
	// "export const FORBIDDEN: readonly PermissionName[] = [ 'a', 'b' ]".
	arrayOf := func(name string) []core.Permission {
		t.Helper()
		re := regexp.MustCompile(`(?s)export const ` + name + `[^=]*=\s*\[(.*?)\]`)
		m := re.FindStringSubmatch(src)
		if m == nil {
			t.Fatalf("web/src/api/permissions.ts: no %s array", name)
		}
		var out []core.Permission
		for _, q := range regexp.MustCompile(`'([^']*)'`).FindAllStringSubmatch(m[1], -1) {
			out = append(out, core.Permission(q[1]))
		}
		return out
	}
	if got, want := arrayOf("PERMISSIONS"), core.AllPermissions; !slices.Equal(got, want) {
		t.Fatalf("PERMISSIONS %v, the vocabulary is %v", got, want)
	}
	if got, want := arrayOf("FORBIDDEN"), core.ForbiddenZone; !slices.Equal(got, want) {
		t.Fatalf("FORBIDDEN %v, the forbidden zone is %v", got, want)
	}

	// The template object: one "name: [ ... ]" entry per template.
	re := regexp.MustCompile(`(?s)export const TEMPLATES = \{(.*?)\} as const`)
	m := re.FindStringSubmatch(src)
	if m == nil {
		t.Fatal("web/src/api/permissions.ts: no TEMPLATES object")
	}
	entry := regexp.MustCompile(`(?s)(\w+):\s*\[(.*?)\]`)
	seen := map[string]bool{}
	for _, e := range entry.FindAllStringSubmatch(m[1], -1) {
		name, body := e[1], e[2]
		var got []core.Permission
		for _, q := range regexp.MustCompile(`'([^']*)'`).FindAllStringSubmatch(body, -1) {
			got = append(got, core.Permission(q[1]))
		}
		want, ok := core.TemplatePermissions(name)
		if !ok {
			t.Errorf("template %q is not one of the server's templates", name)
			continue
		}
		seen[name] = true
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("template %q: %v, the server's is %v", name, got, want)
		}
	}
	for _, name := range []string{core.TemplateRead, core.TemplateOperate, core.TemplateAdmin} {
		if !seen[name] {
			t.Errorf("template %q is missing from web/src/api/permissions.ts", name)
		}
	}
	// The i18n names every permission, so no row renders its raw code.
	zh, err := os.ReadFile("../../web/src/i18n/zh-CN.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range core.AllPermissions {
		if !strings.Contains(string(zh), "'"+string(p)+"':") {
			t.Errorf("web/src/i18n/zh-CN.ts has no permission.names entry for %q", p)
		}
	}
}
