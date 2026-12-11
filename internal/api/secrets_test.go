package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// TestDefinitionSecrets is SPEC-0013 B1: a read-only token, an AI agent
// and a viewer see env values and the secret arguments of commands as
// <redacted> in units, jobs, audit details, diagnoses and the event
// stream; a person with units:exec sees them as they are. A token can send
// a unit it read back with another field changed (the placeholders stand
// for the current values), but cannot change the secrets themselves.
func TestDefinitionSecrets(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	admin := e.admin()
	y := "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: sec, group: g}\nspec:\n  provider: process\n  enabled: false\n" +
		"  health: {type: cmd, command: [/bin/true, --password=hp-secret-3]}\n" +
		"  process:\n    command: [/bin/sh, " + fixture(t, "service.sh") + ", --token, cmd-secret-2, --port, \"8080\"]\n" +
		"    env: {API_TOKEN: env-secret-1, MODE: prod-mode-4}\n    stop: {timeout: 2s}\n"
	job := admin.submit("POST", "/units", y, nil)
	if job["state"] != "succeeded" {
		t.Fatalf("create %v", job)
	}
	jobID := job["id"].(string)
	secrets := []string{"env-secret-1", "prod-mode-4", "cmd-secret-2", "hp-secret-3"}

	if _, err := e.app.Auth.CreateUser(ctx, "viewer", adminPassword, core.RoleViewer); err != nil {
		t.Fatal(err)
	}
	viewer := e.client("")
	if r := viewer.login("viewer", adminPassword); r.status != 200 {
		t.Fatalf("viewer login %d", r.status)
	}
	agentSecret, _ := e.createAgent(admin, map[string]any{"name": "watcher", "template": "ai_observer"})
	agent, _ := session(t, e.client(agentSecret), nil)
	readTok := e.client(e.token(core.ScopeRead, core.TokenKindToken))
	paths := []string{"/units", "/units/local/process/sec", "/jobs", "/jobs/" + jobID, "/audit",
		"/units/local/process/sec/diagnosis", "/overview"}
	for who, c := range map[string]*client{"read token": readTok, "agent": agent, "viewer": viewer} {
		for _, p := range paths {
			r := c.do("GET", p, nil, nil)
			if r.status != 200 {
				t.Fatalf("%s GET %s: %d %s", who, p, r.status, r.raw)
			}
			for _, s := range secrets {
				if strings.Contains(string(r.raw), s) {
					t.Errorf("%s GET %s leaks %q", who, p, s)
				}
			}
		}
		r := c.do("GET", "/units/local/process/sec", nil, nil)
		proc := r.body["unit"].(map[string]any)["spec"].(map[string]any)["process"].(map[string]any)
		env := proc["env"].(map[string]any)
		if env["API_TOKEN"] != "<redacted>" || env["MODE"] != "<redacted>" {
			t.Errorf("%s env %v", who, env)
		}
		cmd := proc["command"].([]any)
		if cmd[3] != "<redacted>" || cmd[2] != "--token" || cmd[5] != "8080" {
			t.Errorf("%s command %v", who, cmd)
		}
		// The job's spec and the audit's spec_after are cleaned the same way.
		if j := c.do("GET", "/jobs/"+jobID, nil, nil); !strings.Contains(string(j.raw), `"API_TOKEN":"<redacted>"`) {
			t.Errorf("%s job %s", who, j.raw)
		}
	}
	// The event stream (a job's events carry no definitions, but the
	// stream goes through the same filter).
	sctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	evs, st := readTok.openSSE(sctx, "/events/stream?last_event_id=1", nil)
	if st != 200 {
		t.Fatalf("stream %d", st)
	}
	for ev := range evs {
		for _, s := range secrets {
			if strings.Contains(ev.data, s) {
				t.Errorf("event %s leaks %q", ev.typ, s)
			}
		}
	}
	// A person sees the values.
	r := admin.do("GET", "/units/local/process/sec", nil, nil)
	for _, s := range secrets {
		if !strings.Contains(string(r.raw), s) {
			t.Fatalf("admin does not see %q: %s", s, r.raw)
		}
	}

	// A token with units:edit reads the unit, changes its title and sends
	// it back: accepted, the secrets are kept.
	editor := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	got := editor.do("GET", "/units/local/process/sec", nil, nil)
	doc := got.body["unit"].(map[string]any)
	doc["metadata"].(map[string]any)["title"] = "renamed by a token"
	if j := editor.submit("PUT", "/units/local/process/sec", doc, nil); j["state"] != "succeeded" {
		t.Fatalf("round trip %v", j)
	}
	r = admin.do("GET", "/units/local/process/sec", nil, nil)
	if !strings.Contains(string(r.raw), "renamed by a token") {
		t.Fatalf("title not saved: %s", r.raw)
	}
	for _, s := range secrets {
		if !strings.Contains(string(r.raw), s) {
			t.Fatalf("round trip lost %q: %s", s, r.raw)
		}
	}
	// Changing a secret is still for people only.
	doc["spec"].(map[string]any)["process"].(map[string]any)["env"] = map[string]any{"API_TOKEN": "mine", "MODE": "<redacted>"}
	if r := editor.do("PUT", "/units/local/process/sec", doc, nil); r.status != http.StatusForbidden || r.code() != "forbidden_zone" {
		t.Fatalf("token changing env: %d %s", r.status, r.raw)
	}
}
