package api_test

import (
	"net/http"
	"testing"

	"github.com/Aimang2002/elysian/internal/auth"
	"github.com/Aimang2002/elysian/internal/core"
)

// TestSilenceLimits (SPEC-0013 B5): alerts:ack silences one unit or one
// alert for at most 24 hours; a global, wider or longer silence needs a
// person with alerts:rules, whatever a token or an agent holds.
func TestSilenceLimits(t *testing.T) {
	e := newEnv(t, nil)
	_, secret, err := e.app.Auth.CreateToken(t.Context(), auth.TokenRequest{Name: "acker", Statements: []core.Statement{{
		Permissions: []core.Permission{core.PermAlertsRead, core.PermAlertsAck, core.PermAlertsRules}, Resources: core.Resources{All: true},
		Effect: core.EffectAllow}}})
	if err != nil {
		t.Fatal(err)
	}
	tok := e.client(secret)
	sess := e.client("")
	sess.login("admin", adminPassword)
	aiSecret, _ := e.createAgent(sess, map[string]any{"name": "ai-acker", "statements": []map[string]any{
		{"permissions": []string{"alerts:read", "alerts:ack"}, "resources": map[string]any{"all": true}, "effect": "allow"}}})
	ai, _ := session(t, e.client(aiSecret), nil)
	if _, err := e.app.Auth.CreateUser(t.Context(), "op", adminPassword, core.RoleOperator); err != nil {
		t.Fatal(err)
	}
	op := e.client("")
	op.login("op", adminPassword)

	unit := "local/process/web"
	narrow := []map[string]any{
		{"match": map[string]any{"units": []string{unit}}, "duration": "1h"},
		{"match": map[string]any{"units": []string{unit}, "rules": []string{"unit_down"}}, "duration": "24h"},
		{"match": map[string]any{"rules": []string{"host_memory_low"}}, "duration": "2h"},
		{"match": map[string]any{"providers": []string{"docker"}, "rules": []string{"provider_unavailable"}}, "duration": "30m"},
	}
	wide := map[string]map[string]any{
		"all units of a rule": {"match": map[string]any{"rules": []string{"unit_down"}}, "duration": "1h"},
		"a severity":          {"match": map[string]any{"severities": []string{"critical"}}, "duration": "1h"},
		"two units":           {"match": map[string]any{"units": []string{unit, "local/process/db"}}, "duration": "1h"},
		"a provider":          {"match": map[string]any{"providers": []string{"docker"}}, "duration": "1h"},
		"25 hours":            {"match": map[string]any{"units": []string{unit}}, "duration": "25h"},
	}
	for who, c := range map[string]*client{"token with alerts:rules": tok, "AI agent": ai, "operator": op} {
		for i, body := range narrow {
			body["comment"] = "t"
			if r := c.do("POST", "/silences", body, nil); r.status != http.StatusCreated {
				t.Errorf("%s narrow %d: %d %s", who, i, r.status, r.raw)
			}
		}
		for name, body := range wide {
			if r := c.do("POST", "/silences", body, nil); r.status != http.StatusForbidden || r.code() != "forbidden" {
				t.Errorf("%s, %s: %d %s", who, name, r.status, r.raw)
			}
		}
	}
	// A person holding alerts:rules (an admin) may.
	for name, body := range wide {
		if r := sess.do("POST", "/silences", body, nil); r.status != http.StatusCreated {
			t.Errorf("admin session, %s: %d %s", name, r.status, r.raw)
		}
	}
	if r := sess.do("POST", "/silences", map[string]any{"match": map[string]any{"severities": []string{"warning"}}, "duration": "168h"}, nil); r.status != http.StatusCreated {
		t.Fatalf("admin week-long global silence: %d %s", r.status, r.raw)
	}
}
