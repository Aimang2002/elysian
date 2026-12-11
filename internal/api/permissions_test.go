package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Aimang2002/elysian/internal/auth"
	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/provider/docker/dockertest"
)

func unitIDs(r resp) []string {
	var out []string
	for _, x := range r.body["items"].([]any) {
		out = append(out, x.(map[string]any)["id"].(string))
	}
	return out
}

// TestDockerOnlyToken is the A3 acceptance scenario: a token holding
// units:read and units:control on providers [docker] restarts docker
// units, gets forbidden for a process unit and for any stop, and only sees
// docker units; an explicit deny beats an allow; /auth/me shows the grant.
func TestDockerOnlyToken(t *testing.T) {
	e, d, admin := dockerEnv(t)
	d.Add(dockertest.Container{Name: "web", Status: "running", RestartPolicy: "always"})
	if j := admin.submit("POST", "/units", "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: web}\nspec:\n  provider: docker\n  enabled: true\n  docker: {container: web}\n", nil); j["state"] != "succeeded" {
		t.Fatalf("docker unit %v", j)
	}
	// A person defines the process unit (SPEC-0012).
	if j := e.admin().submit("POST", "/units", unitYAML(t, "svc", false, ""), nil); j["state"] != "succeeded" {
		t.Fatalf("process unit %v", j)
	}
	admin.waitUnit("/units/local/docker/web", func(s map[string]any) bool { return s["phase"] == "running" })
	mk := func(stmts ...core.Statement) *client {
		_, secret, err := e.app.Auth.CreateToken(context.Background(), auth.TokenRequest{Name: "scoped", Statements: stmts})
		if err != nil {
			t.Fatal(err)
		}
		return e.client(secret)
	}
	scoped := mk(core.Statement{Permissions: []core.Permission{core.PermUnitsRead, core.PermUnitsControl},
		Resources: core.Resources{Providers: []string{"docker"}}, Effect: core.EffectAllow})

	// (The token has no jobs:read, so the admin follows the job.)
	rs := scoped.do("POST", "/units/local/docker/web/actions/restart", map[string]any{"reason": "scoped"}, nil)
	if rs.status != http.StatusAccepted {
		t.Fatalf("docker restart %d %s", rs.status, rs.raw)
	}
	if j := admin.waitJob(rs.body["id"].(string)); j["state"] != "succeeded" {
		t.Fatalf("docker restart %v", j)
	}
	if r := scoped.do("GET", "/jobs/"+rs.body["id"].(string), nil, nil); r.status != 403 {
		t.Fatalf("jobs:read not granted: %d", r.status)
	}
	if r := scoped.do("POST", "/units/local/process/svc/actions/restart", nil, nil); r.status != 403 || r.code() != "forbidden" {
		t.Fatalf("process restart: %d %s", r.status, r.raw)
	}
	for _, path := range []string{"/units/local/docker/web/actions/stop", "/units/local/process/svc/actions/stop"} {
		if r := scoped.do("POST", path, nil, nil); r.status != 403 || r.code() != "forbidden" {
			t.Fatalf("stop %s: %d %s", path, r.status, r.raw)
		}
	}
	if got := unitIDs(scoped.do("GET", "/units", nil, nil)); len(got) != 1 || got[0] != "local/docker/web" {
		t.Fatalf("list %v", got)
	}
	if r := scoped.do("GET", "/units/local/process/svc", nil, nil); r.status != 403 {
		t.Fatalf("get process unit: %d", r.status)
	}
	ov := scoped.do("GET", "/overview", nil, nil)
	if c := ov.body["counts"].(map[string]any)["total"]; c != float64(1) {
		t.Fatalf("overview total %v", c)
	}
	// A batch must cover every target and names the one it does not.
	r := scoped.do("POST", "/actions/batch", map[string]any{"action": "restart", "targets": map[string]any{"ids": []string{"local/docker/web", "local/process/svc"}}}, nil)
	if r.status != 403 || !strings.Contains(string(r.raw), "local/process/svc") {
		t.Fatalf("batch: %d %s", r.status, r.raw)
	}
	// /auth/me shows the effective permissions.
	me := scoped.do("GET", "/auth/me", nil, nil)
	ep := me.body["effective_permissions"].(map[string]any)
	if ep["version"] != float64(core.PermissionsVersion) || !strings.Contains(string(me.raw), `"providers":["docker"]`) {
		t.Fatalf("me %s", me.raw)
	}
	// Explicit deny beats allow.
	denied := mk(core.Statement{Permissions: []core.Permission{core.PermUnitsRead, core.PermUnitsControl}, Resources: core.Resources{All: true}, Effect: core.EffectAllow},
		core.Statement{Permissions: []core.Permission{core.PermUnitsControl}, Resources: core.Resources{Units: []string{"local/docker/web"}}, Effect: core.EffectDeny})
	if r := denied.do("POST", "/units/local/docker/web/actions/restart", nil, nil); r.status != 403 || !strings.Contains(string(r.raw), "explicitly denied") {
		t.Fatalf("deny: %d %s", r.status, r.raw)
	}
	if r := denied.do("POST", "/units/local/process/svc/actions/start", nil, nil); r.status != http.StatusAccepted {
		t.Fatalf("allowed elsewhere %d %s", r.status, r.raw)
	}
	// Token creation over HTTP: unknown or forbidden permissions are
	// refused; tokens cannot create tokens.
	sess := e.client("")
	sess.login("admin", adminPassword)
	for _, perm := range []string{"units:fly", "tokens:manage"} {
		r := sess.do("POST", "/tokens", map[string]any{"name": "x", "statements": []any{map[string]any{"permissions": []string{perm}, "resources": map[string]any{"all": true}, "effect": "allow"}}}, nil)
		if r.status != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", perm, r.status, r.raw)
		}
	}
	if r := sess.do("POST", "/tokens", map[string]any{"name": "x", "template": "read", "never_expires": true}, nil); r.status != http.StatusBadRequest {
		t.Fatalf("never without confirmation: %d %s", r.status, r.raw)
	}
	if r := sess.do("POST", "/tokens", map[string]any{"name": "x", "template": "read", "never_expires": true, "confirm_never_expires": true}, nil); r.status != 201 || r.body["expires_at"] != nil {
		t.Fatalf("never with confirmation: %d %s", r.status, r.raw)
	}
	if r := scoped.do("POST", "/tokens", map[string]any{"name": "x", "template": "read"}, nil); r.status != 403 {
		t.Fatalf("token creating a token: %d", r.status)
	}
}
