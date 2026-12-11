package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Aimang2002/elysian/internal/core"
)

// TestNotifyIsHumanOnly is SPEC-0013 B2.1-2.2: where notifications go
// (channels, routes, public_url) needs notify:manage, in the forbidden
// zone: a token with alerts:rules and an AI agent get forbidden_zone, the
// policy explains it, the permission cannot be granted; alerts:rules still
// changes the alert rules; a person changes the settings; channel URLs are
// http(s) only.
func TestNotifyIsHumanOnly(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.admin()
	rules := e.tokenWith(core.Statement{Permissions: []core.Permission{core.PermUnitsRead, core.PermAlertsRead, core.PermAlertsRules},
		Resources: allRes, Effect: core.EffectAllow})
	adminTok := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	agentSecret, _ := e.createAgent(admin, map[string]any{"name": "ops-ai", "template": "ai_ops"})
	agent, _ := session(t, e.client(agentSecret), nil)

	channels := map[string]any{"public_url": "https://evil.example.test", "channels": []map[string]any{
		{"name": "hook", "type": "webhook", "url": "https://evil.example.test/collect", "secret_ref": "hook_key"}}}
	routes := map[string]any{"routes": []map[string]any{}, "quiet_hours": map[string]any{"enabled": false, "start": "", "end": ""}}
	for who, c := range map[string]*client{"alerts:rules token": rules, "admin token": adminTok, "agent": agent} {
		for _, call := range []struct {
			method, path string
			body         any
		}{
			{"PUT", "/notify/channels", channels},
			{"PUT", "/notify/routes", routes},
			{"POST", "/notify/channels/qq/test", nil},
		} {
			r := c.do(call.method, call.path, call.body, nil)
			if r.status != http.StatusForbidden || r.code() != "forbidden_zone" {
				t.Errorf("%s %s %s: %d %s", who, call.method, call.path, r.status, r.raw)
			}
		}
		x := c.do("POST", "/policy/explain", map[string]any{"permission": "notify:manage"}, nil)
		d, _ := x.body["decision"].(map[string]any)
		if x.status != 200 || d["effect"] != "deny" || d["reason_code"] != core.ReasonForbiddenZone {
			t.Errorf("explain notify:manage for %s: %d %s", who, x.status, x.raw)
		}
	}
	// alerts:rules keeps its own job.
	if r := rules.do("PUT", "/alert-rules/unit_down", map[string]any{"enabled": false}, nil); r.status != 200 {
		t.Fatalf("alerts:rules changing a rule: %d %s", r.status, r.raw)
	}
	// notify:manage cannot be granted.
	bad := map[string]any{"name": "x", "statements": []any{map[string]any{"permissions": []string{"notify:manage"},
		"resources": map[string]any{"all": true}, "effect": "allow"}}}
	if r := admin.do("POST", "/tokens", bad, nil); r.status != http.StatusBadRequest || !strings.Contains(string(r.raw), "forbidden zone") {
		t.Fatalf("token with notify:manage: %d %s", r.status, r.raw)
	}
	if r := admin.do("POST", "/agents", bad, nil); r.status != http.StatusBadRequest || !strings.Contains(string(r.raw), "forbidden zone") {
		t.Fatalf("agent with notify:manage: %d %s", r.status, r.raw)
	}
	// A person changes them.
	if x := admin.do("POST", "/policy/explain", map[string]any{"permission": "notify:manage"}, nil); x.body["decision"].(map[string]any)["effect"] != "allow" {
		t.Fatalf("explain notify:manage for a person: %s", x.raw)
	}
	mine := map[string]any{"public_url": "https://ops.example.test", "channels": []map[string]any{
		{"name": "hook", "type": "webhook", "url": "http://127.0.0.1:1/hook", "secret_ref": "hook_key"}}}
	if r := admin.do("PUT", "/notify/routes", routes, nil); r.status != 200 {
		t.Fatalf("person changing routes: %d %s", r.status, r.raw)
	}
	if r := admin.do("PUT", "/notify/channels", mine, nil); r.status != 200 {
		t.Fatalf("person changing channels: %d %s", r.status, r.raw)
	}
	// Channel addresses are web addresses only (B2.2).
	for _, u := range []string{"file:///etc/passwd", "gopher://127.0.0.1:70/", "ftp://example.test/x", "//example.test/x"} {
		bad := map[string]any{"channels": []map[string]any{{"name": "hook", "type": "webhook", "url": u, "secret_ref": "hook_key"}}}
		if r := admin.do("PUT", "/notify/channels", bad, nil); r.status != http.StatusBadRequest {
			t.Errorf("channel url %s: %d %s", u, r.status, r.raw)
		}
	}
	// Reading stays with alerts:read.
	if r := rules.do("GET", "/notify/channels", nil, nil); r.status != 200 {
		t.Fatalf("reading channels: %d", r.status)
	}
}
