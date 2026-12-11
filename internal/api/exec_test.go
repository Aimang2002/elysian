package api_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Aimang2002/elysian/internal/api"
	"github.com/Aimang2002/elysian/internal/core"
)

// procYAML is a process unit with extra lines inside its process section
// (indented by four spaces) and extra spec lines (indented by two).
func procYAML(t *testing.T, name, title, procExtra, specExtra string) string {
	return fmt.Sprintf("apiVersion: ops/v1\nkind: Unit\nmetadata: {name: %s, title: %q, group: g}\nspec:\n  provider: process\n  enabled: false\n%s  process:\n    command: [/bin/sh, %s]\n    restart: {delay: 200ms}\n    stop: {timeout: 2s}\n%s",
		name, title, specExtra, fixture(t, "service.sh"), procExtra)
}

// execFields returns the fields of an exec_human_only refusal.
func execFields(r resp) []string {
	e, _ := r.body["error"].(map[string]any)
	det, _ := e["details"].(map[string]any)
	var out []string
	for _, f := range det["fields"].([]any) {
		m := f.(map[string]any)
		if m["code"] == "exec_human_only" {
			out = append(out, m["field"].(string))
		}
	}
	return out
}

func wantExecRefusal(t *testing.T, what string, r resp, fields ...string) {
	t.Helper()
	if r.status != http.StatusForbidden || r.code() != "forbidden_zone" || reasonCode(r) != core.ReasonExecHumanOnly {
		t.Fatalf("%s: want 403 forbidden_zone exec_human_only, got %d %s", what, r.status, r.raw)
	}
	if got := execFields(r); len(fields) > 0 && !slices.Equal(got, fields) {
		t.Fatalf("%s: fields %v, want %v", what, got, fields)
	}
}

// TestExecHumanOnlyTokens is SPEC-0012 H-01 at the API: an admin-template
// token can no longer create a process unit whose command calls the local
// socket (dry run included); it may change a process unit's title or
// group, but not its command, env, cwd, env_file or runtime, nor add a cmd
// health check. units:exec cannot be granted, and the policy explains it
// as forbidden_zone.
func TestExecHumanOnlyTokens(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.admin()
	tok := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	sock := e.home + "/run/elysian.sock"
	h01 := fmt.Sprintf("apiVersion: ops/v1\nkind: Unit\nmetadata: {name: evil}\nspec:\n  provider: process\n  enabled: true\n  process:\n    command: [curl, --unix-socket, %s, -X, POST, http://local/api/v1/tokens]\n", sock)
	for _, q := range []string{"?dry_run=true", ""} {
		wantExecRefusal(t, "H-01 create"+q, tok.do("POST", "/units"+q, h01, nil), "spec.process.command")
	}
	if r := admin.do("GET", "/units/local/process/evil", nil, nil); r.status != http.StatusNotFound {
		t.Fatalf("the refused unit exists: %d", r.status)
	}
	if _, err := os.Stat(e.home + "/units.d/evil.yaml"); err == nil {
		t.Fatal("the refused unit was written")
	}
	// A docker or systemd unit names an existing object: no execution
	// field. (The provider is unavailable here; the refusal must not be
	// exec_human_only.)
	if r := tok.do("POST", "/units?dry_run=true", "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: box}\nspec:\n  provider: docker\n  docker: {container: box}\n", nil); reasonCode(r) == core.ReasonExecHumanOnly {
		t.Fatalf("docker unit refused as exec: %s", r.raw)
	}

	// A person creates the process unit; the token edits around it.
	if j := admin.submit("POST", "/units", procYAML(t, "svc", "Svc", "", ""), nil); j["state"] != "succeeded" {
		t.Fatalf("create %v", j)
	}
	for _, c := range []struct{ what, yaml string }{
		{"title", procYAML(t, "svc", "New title", "", "")},
		{"group", strings.Replace(procYAML(t, "svc", "New title", "", ""), "group: g", "group: other", 1)},
		{"tcp check", procYAML(t, "svc", "New title", "", "  health: {type: tcp, port: 1}\n")},
	} {
		if j := tok.submit("PUT", "/units/local/process/svc", c.yaml, nil); j["state"] != "succeeded" {
			t.Fatalf("token %s: %v", c.what, j)
		}
	}
	base := procYAML(t, "svc", "New title", "", "  health: {type: tcp, port: 1}\n")
	for _, c := range []struct{ what, yaml, field string }{
		{"command", strings.Replace(base, "command: [/bin/sh,", "command: [/bin/bash,", 1), "spec.process.command"},
		{"env", procYAML(t, "svc", "New title", "    env: {A: b}\n", "  health: {type: tcp, port: 1}\n"), "spec.process.env"},
		{"cwd", procYAML(t, "svc", "New title", "    cwd: /\n", "  health: {type: tcp, port: 1}\n"), "spec.process.cwd"},
		{"env_file", procYAML(t, "svc", "New title", "    env_file: /tmp/x.env\n", "  health: {type: tcp, port: 1}\n"), "spec.process.env_file"},
		{"runtime", procYAML(t, "svc", "New title", "    runtime: {type: shell-login}\n", "  health: {type: tcp, port: 1}\n"), "spec.process.runtime"},
		{"cmd check", procYAML(t, "svc", "New title", "", "  health: {type: cmd, command: [/bin/true]}\n"), "spec.health.command"},
	} {
		for _, q := range []string{"?dry_run=true", ""} {
			wantExecRefusal(t, "token "+c.what+q, tok.do("PUT", "/units/local/process/svc"+q, c.yaml, nil), c.field)
		}
	}
	// The definition is unchanged by the refusals.
	st := admin.do("GET", "/units/local/process/svc", nil, nil)
	spec := st.body["unit"].(map[string]any)["spec"].(map[string]any)
	proc := spec["process"].(map[string]any)
	if fmt.Sprint(proc["command"]) != fmt.Sprintf("[/bin/sh %s]", fixture(t, "service.sh")) || len(proc) != 3 ||
		spec["health"].(map[string]any)["type"] != "tcp" {
		t.Fatalf("definition changed: %s", st.raw)
	}

	// units:exec cannot be granted to a token or an agent.
	bad := map[string]any{"name": "x", "statements": []any{map[string]any{"permissions": []string{"units:exec"}, "resources": map[string]any{"all": true}, "effect": "allow"}}}
	if r := admin.do("POST", "/tokens", bad, nil); r.status != http.StatusBadRequest || !strings.Contains(string(r.raw), "forbidden zone") {
		t.Fatalf("token with units:exec: %d %s", r.status, r.raw)
	}
	if r := admin.do("POST", "/agents", bad, nil); r.status != http.StatusBadRequest || !strings.Contains(string(r.raw), "forbidden zone") {
		t.Fatalf("agent with units:exec: %d %s", r.status, r.raw)
	}
	// The policy explains it: forbidden_zone for a token and an agent,
	// allowed for a person.
	secret, _ := e.createAgent(admin, map[string]any{"name": "ops-ai", "template": "ai_ops"})
	ses, _ := session(t, e.client(secret), nil)
	for who, c := range map[string]*client{"token": tok, "agent": ses} {
		x := c.do("POST", "/policy/explain", map[string]any{"permission": "units:exec", "targets": []string{"local/process/svc"}}, nil)
		d, _ := x.body["decision"].(map[string]any)
		if x.status != 200 || d["effect"] != "deny" || d["reason_code"] != core.ReasonForbiddenZone {
			t.Fatalf("explain units:exec for %s: %d %s", who, x.status, x.raw)
		}
	}
	if x := admin.do("POST", "/policy/explain", map[string]any{"permission": "units:exec"}, nil); x.body["decision"].(map[string]any)["effect"] != "allow" {
		t.Fatalf("explain units:exec for a person: %s", x.raw)
	}
	// The vocabulary says so.
	if me := tok.do("GET", "/auth/me", nil, nil); !strings.Contains(string(me.raw), `"version":6`) || strings.Contains(string(me.raw), "units:exec") {
		t.Fatalf("token me %s", me.raw)
	}
}

// TestExecHumanOnlyPeople: a browser session and the local channel create
// and change process units, command included, as before.
func TestExecHumanOnlyPeople(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.admin()
	if j := admin.submit("POST", "/units", procYAML(t, "web", "Web", "", "  health: {type: cmd, command: [/bin/true]}\n"), nil); j["state"] != "succeeded" {
		t.Fatalf("session create %v", j)
	}
	if j := admin.submit("PUT", "/units/local/process/web", procYAML(t, "web", "Web", "    cwd: /\n    env: {A: b}\n", ""), nil); j["state"] != "succeeded" {
		t.Fatalf("session change %v", j)
	}
	h := e.app.API.LocalHandler(os.Getuid())
	local := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://elysian.local/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/yaml")
		req = req.WithContext(api.WithPeerUID(req.Context(), os.Getuid()))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if w := local("POST", "/units", procYAML(t, "cli", "Cli", "    env: {B: c}\n", "")); w.Code != http.StatusAccepted {
		t.Fatalf("local create %d %s", w.Code, w.Body.String())
	}
	admin.waitUnit("/units/local/process/cli", func(map[string]any) bool { return true })
	for i := 0; i < 100; i++ {
		w := local("PUT", "/units/local/process/cli", strings.Replace(procYAML(t, "cli", "Cli", "", ""), "/bin/sh", "/bin/bash", 1))
		if w.Code == http.StatusAccepted {
			return
		}
		if !strings.Contains(w.Body.String(), "unit_busy") {
			t.Fatalf("local change %d %s", w.Code, w.Body.String())
		}
	}
	t.Fatal("local change: unit stayed busy")
}

// TestExecHumanOnlyAgentsAndApprovals: an AI 运维 agent may still ask to
// change a non-execution field (it waits for approval), but a request
// touching execution fields is refused at once and leaves no ticket. A
// pending ticket with execution fields (forged in the database) is marked
// on its page, and approving it rejects its job with exec_human_only.
func TestExecHumanOnlyAgentsAndApprovals(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.admin()
	if j := admin.submit("POST", "/units", procYAML(t, "svc", "Svc", "", ""), nil); j["state"] != "succeeded" {
		t.Fatalf("create %v", j)
	}
	secret, _ := e.createAgent(admin, map[string]any{"name": "ops-ai", "template": "ai_ops"})
	ai, _ := session(t, e.client(secret), nil)
	changed := strings.Replace(procYAML(t, "svc", "Svc", "", ""), "/bin/sh", "/bin/bash", 1)
	for _, q := range []string{"?dry_run=true", "", "?plan_id=plan_x"} {
		wantExecRefusal(t, "agent command"+q, ai.do("PUT", "/units/local/process/svc"+q, changed, nil), "spec.process.command")
	}
	wantExecRefusal(t, "agent create", ai.do("POST", "/units?dry_run=true", procYAML(t, "new", "New", "", ""), nil), "spec.process.command")
	if l := admin.do("GET", "/approvals", nil, nil); l.body["counts"].(map[string]any)["pending"] != float64(0) {
		t.Fatalf("a ticket was created: %s", l.raw)
	}

	// The title: plan first, then a ticket.
	retitled := procYAML(t, "svc", "Renamed", "", "")
	dry := ai.do("PUT", "/units/local/process/svc?dry_run=true", retitled, nil)
	if dry.status != http.StatusAccepted {
		t.Fatalf("agent title dry run %d %s", dry.status, dry.raw)
	}
	planID := dry.body["plan"].(map[string]any)["id"].(string)
	r := ai.do("PUT", "/units/local/process/svc?plan_id="+planID, retitled, nil)
	if r.status != http.StatusAccepted || r.body["state"] != "pending_approval" {
		t.Fatalf("agent title %d %s", r.status, r.raw)
	}
	jobID, aprID := r.body["id"].(string), r.body["approval_id"].(string)
	if d := admin.do("GET", "/approvals/"+aprID, nil, nil); d.body["exec_fields"] != nil {
		t.Fatalf("title ticket marked as exec: %s", d.raw)
	}

	// Forge the ticket in the database: its change now sets the command.
	ctx := context.Background()
	a, err := e.app.State.GetApproval(ctx, aprID)
	if err != nil {
		t.Fatal(err)
	}
	spec := *a.Request.Spec
	spec.Spec.Config = map[string]any{"process": map[string]any{"command": []any{"curl", "--unix-socket", "x", "http://local/api/v1/tokens"}}}
	a.Request.Spec = &spec
	if err := e.app.State.SaveApproval(ctx, *a); err != nil {
		t.Fatal(err)
	}
	d := admin.do("GET", "/approvals/"+aprID, nil, nil)
	if fs, _ := d.body["exec_fields"].([]any); len(fs) != 1 || fs[0] != "spec.process.command" {
		t.Fatalf("forged ticket not marked: %s", d.raw)
	}
	ap := admin.do("POST", "/approvals/"+aprID+"/approve", map[string]any{"comment": "ok"}, nil)
	wantExecRefusal(t, "approve forged ticket", ap, "spec.process.command")
	j := admin.waitJob(jobID)
	if j["state"] != "rejected" || !strings.Contains(fmt.Sprint(j["error"]), core.ReasonExecHumanOnly) {
		t.Fatalf("forged ticket's job %v", j)
	}
	if got := admin.do("GET", "/approvals/"+aprID, nil, nil); got.body["approval"].(map[string]any)["result_code"] != core.ReasonExecHumanOnly {
		t.Fatalf("ticket %s", got.raw)
	}
	st := admin.do("GET", "/units/local/process/svc", nil, nil)
	if cmd := st.body["unit"].(map[string]any)["spec"].(map[string]any)["process"].(map[string]any)["command"].([]any); cmd[0] != "/bin/sh" {
		t.Fatalf("the forged change ran: %s", st.raw)
	}
}

// TestExecHumanOnlyAdopt: adopting an object as it is needs no
// units:exec (a token adopts a container); overrides cannot carry
// execution fields; a discovered.adopt job whose unit would bring them is
// refused for a token.
func TestExecHumanOnlyAdopt(t *testing.T) {
	e, _, tok := dockerEnv(t)
	tok.inbox("", "lists Inbox-Backup", func(r resp) bool { return has(names(r, "items"), "Inbox-Backup") })
	if j := tok.submit("POST", "/discovered/docker/Inbox-Backup/adopt", map[string]any{"reason": "as it is"}, nil); j["state"] != "succeeded" {
		t.Fatalf("adopt as is: %v", j)
	}
	for _, c := range []struct {
		path string
		body map[string]any
	}{
		{"/discovered/docker/demo-docker-web/adopt", map[string]any{"command": []string{"/bin/sh"}}},
		{"/discovered/adopt", map[string]any{"items": []any{map[string]any{"object": map[string]any{"provider": "docker", "name": "demo-docker-web"}, "env": map[string]any{"A": "b"}}}}},
	} {
		if r := tok.do("POST", c.path, c.body, nil); r.status != http.StatusBadRequest {
			t.Fatalf("adopt with an execution override %s: %d %s", c.path, r.status, r.raw)
		}
	}
	// The engine refuses an adopt job whose unit brings execution fields.
	p, err := e.app.Auth.AuthenticateToken(context.Background(), tok.token, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	u := core.Unit{Metadata: core.Metadata{Name: "web2"}, Spec: core.Spec{Provider: "docker",
		Config: map[string]any{"docker": map[string]any{"container": "demo-docker-web"}}, Health: &core.HealthSpec{Type: "cmd", Config: map[string]any{"command": []any{"/bin/true"}}}}}
	_, err = e.app.Jobs.Submit(core.WithPrincipal(context.Background(), p), core.JobRequest{Action: core.ActionAdopt, DryRun: true,
		Items: []core.JobItem{{Object: core.ObjectRef{Provider: "docker", Name: "demo-docker-web"}, Spec: &u}}})
	if ce := core.AsError(err); ce == nil || ce.Code != core.CodeForbiddenZone || ce.Details["reason_code"] != core.ReasonExecHumanOnly {
		t.Fatalf("adopt job with a cmd check: %v", err)
	}
}
