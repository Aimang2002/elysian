package api_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Aimang2002/elysian/internal/auth"
	"github.com/Aimang2002/elysian/internal/core"
)

// Fake channel secrets for the leak test; no API response may contain them.
var fakeSecrets = map[string]string{
	"napcat_token":   "leak-check-napcat-5c1e",
	"bark_key":       "leak-check-bark-77ab",
	"serverchan_key": "leak-check-sendkey-90fd",
	"hook_key":       "leak-check-hmac-31c2",
}

// fakeNotify is a local stand-in for every notification service.
func fakeNotify(t *testing.T) (*httptest.Server, func() int) {
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		mu.Lock()
		n++
		mu.Unlock()
		switch {
		case strings.HasPrefix(r.URL.Path, "/qq/"):
			_, _ = io.WriteString(w, `{"status":"ok","retcode":0}`)
		case strings.HasPrefix(r.URL.Path, "/bark/"):
			_, _ = io.WriteString(w, `{"code":200}`)
		default:
			_, _ = io.WriteString(w, `{"code":0}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() int { mu.Lock(); defer mu.Unlock(); return n }
}

func writeSecrets(t *testing.T, home string) {
	var b strings.Builder
	for k, v := range fakeSecrets {
		b.WriteString(k + ": " + v + "\n")
	}
	if err := os.WriteFile(filepath.Join(home, "secrets.yaml"), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAlertingAPIAndNoSecretLeaks(t *testing.T) {
	e := newEnv(t, nil)
	writeSecrets(t, e.home)
	svc, count := fakeNotify(t)
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()
	c := e.client("")
	if r := c.login("admin", adminPassword); r.status != 200 {
		t.Fatalf("login: %d", r.status)
	}
	var bodies []string
	check := func(what string, r resp) {
		t.Helper()
		bodies = append(bodies, what+": "+string(r.raw))
	}

	r := c.do("PUT", "/notify/routes", map[string]any{
		"routes": []map[string]any{
			{"name": "critical", "match": map[string]any{"severities": []string{"critical"}}, "channels": []string{"qq", "bark"}},
			{"name": "warning", "match": map[string]any{"severities": []string{"warning"}}, "channels": []string{"qq"}},
		},
		"quiet_hours": map[string]any{"enabled": true, "start": "23:00", "end": "08:00"},
	}, nil)
	if r.status != 200 {
		t.Fatalf("put routes: %d %s", r.status, r.raw)
	}
	check("put routes", r)
	r = c.do("PUT", "/notify/channels", map[string]any{
		"public_url": "https://ops.example.test",
		"channels": []map[string]any{
			{"name": "qq", "type": "qq", "url": svc.URL + "/qq", "secret_ref": "napcat_token", "user_id": "10001"},
			{"name": "bark", "type": "bark", "url": svc.URL + "/bark", "secret_ref": "bark_key"},
			{"name": "sc", "type": "serverchan", "url": closedURL, "secret_ref": "serverchan_key"},
			{"name": "hook", "type": "webhook", "url": svc.URL + "/hook", "secret_ref": "hook_key"},
			{"name": "nokey", "type": "bark", "url": svc.URL + "/bark", "secret_ref": "not_there"},
		},
	}, nil)
	if r.status != 200 {
		t.Fatalf("put channels: %d %s", r.status, r.raw)
	}
	check("put channels", r)
	if r := c.do("PUT", "/notify/routes", map[string]any{"routes": []map[string]any{{"name": "x", "match": map[string]any{}, "channels": []string{"nope"}}},
		"quiet_hours": map[string]any{"enabled": false, "start": "", "end": ""}}, nil); r.status != 400 {
		t.Fatalf("a route to an undefined channel must be refused: %d", r.status)
	}

	for _, ch := range []string{"qq", "bark", "sc", "hook", "nokey"} {
		r := c.do("POST", "/notify/channels/"+ch+"/test", nil, nil)
		if r.status != 200 {
			t.Fatalf("test %s: %d %s", ch, r.status, r.raw)
		}
		check("test "+ch, r)
		ok, _ := r.body["ok"].(bool)
		if want := ch == "qq" || ch == "bark" || ch == "hook"; ok != want {
			t.Fatalf("test %s: ok=%v, %s", ch, ok, r.raw)
		}
	}
	if n := count(); n != 3 {
		t.Fatalf("fake service got %d requests, want 3", n)
	}

	// Channel view: configured or not, never the value.
	r = c.do("GET", "/notify/channels", nil, nil)
	for _, raw := range r.body["channels"].([]any) {
		ch := raw.(map[string]any)
		want := ch["name"] != "nokey"
		if ch["secret_configured"] != want {
			t.Fatalf("secret_configured of %v: %v", ch["name"], ch["secret_configured"])
		}
	}

	// Rules and silences.
	r = c.do("PUT", "/alert-rules/unit_down", map[string]any{"for": "30s", "severity": "critical"}, nil)
	if r.status != 200 || r.body["for"] != "30s" || r.body["severity"] != "critical" {
		t.Fatalf("put rule: %d %s", r.status, r.raw)
	}
	if r := c.do("PUT", "/alert-rules/nope", map[string]any{"enabled": false}, nil); r.status != 404 {
		t.Fatalf("unknown rule: %d", r.status)
	}
	if _, err := os.Stat(filepath.Join(e.home, "alerts.d", "unit_down.yaml")); err != nil {
		t.Fatalf("rule override file: %v", err)
	}
	r = c.do("POST", "/silences", map[string]any{"match": map[string]any{"rules": []string{"disk_usage"}}, "duration": "1h", "comment": "test"}, nil)
	if r.status != 201 {
		t.Fatalf("silence: %d %s", r.status, r.raw)
	}
	silenceID, _ := r.body["id"].(string)
	if r := c.do("POST", "/silences", map[string]any{"match": map[string]any{}, "duration": "1h"}, nil); r.status != 400 {
		t.Fatalf("empty silence: %d", r.status)
	}
	r = c.do("GET", "/alerts?state=active", nil, nil)
	if r.status != 200 || r.body["counts"] == nil {
		t.Fatalf("alerts: %d %s", r.status, r.raw)
	}
	if r := c.do("GET", "/alerts?state=bogus", nil, nil); r.status != 400 {
		t.Fatalf("bad state: %d", r.status)
	}
	if r := c.do("GET", "/alerts/al_missing", nil, nil); r.status != 404 {
		t.Fatalf("missing alert: %d", r.status)
	}

	// Every read endpoint, as admin: no response contains a secret.
	for _, rt := range e.app.API.Routes() {
		if rt.Method != "GET" || strings.HasSuffix(rt.Path, "/events/stream") || strings.HasSuffix(rt.Path, "/logs") {
			continue
		}
		p := rt.Path
		for _, v := range []string{"{node}", "{provider}", "{name}", "{job_id}", "{boot_id}", "{token_id}", "{alert_id}", "{silence_id}"} {
			p = strings.ReplaceAll(p, v, "x")
		}
		check("GET "+p, c.do("GET", p, nil, nil))
	}
	check("audit", c.do("GET", "/audit?limit=200", nil, nil))
	if r := c.do("DELETE", "/silences/"+silenceID, nil, nil); r.status != 204 {
		t.Fatalf("delete silence: %d", r.status)
	}
	all := strings.Join(bodies, "\n")
	for name, v := range fakeSecrets {
		if strings.Contains(all, v) {
			t.Fatalf("secret %s appears in an API response", name)
		}
	}
	if !strings.Contains(all, "notify.channels.test") {
		t.Fatal("the audit should record channel tests")
	}
}

func TestAlertEndpointsPermissions(t *testing.T) {
	e := newEnv(t, nil)
	mk := func(perms ...core.Permission) *client {
		stmts := []core.Statement{{Permissions: perms, Resources: core.Resources{All: true}, Effect: core.EffectAllow}}
		_, secret, err := e.app.Auth.CreateToken(context.Background(), auth.TokenRequest{Name: "t", Statements: stmts})
		if err != nil {
			t.Fatal(err)
		}
		return e.client(secret)
	}
	reader := mk(core.PermAlertsRead)
	if r := reader.do("GET", "/alerts", nil, nil); r.status != 200 {
		t.Fatalf("alerts:read lists: %d", r.status)
	}
	if r := reader.do("POST", "/silences", map[string]any{"match": map[string]any{"rules": []string{"unit_down"}}, "duration": "1h"}, nil); r.status != 403 {
		t.Fatalf("silencing needs alerts:ack: %d", r.status)
	}
	if r := reader.do("PUT", "/alert-rules/unit_down", map[string]any{"enabled": false}, nil); r.status != 403 {
		t.Fatalf("rules need alerts:rules: %d", r.status)
	}
	if r := reader.do("POST", "/notify/channels/qq/test", nil, nil); r.status != 403 || r.code() != "forbidden_zone" {
		t.Fatalf("tests need notify:manage (SPEC-0013): %d %s", r.status, r.raw)
	}
	none := mk(core.PermUnitsRead)
	if r := none.do("GET", "/alerts", nil, nil); r.status != 403 {
		t.Fatalf("units:read alone cannot read alerts: %d", r.status)
	}
	// Resource scope: a token for one unit sees only that unit's alerts.
	ctx := context.Background()
	for _, n := range []string{"a", "b"} {
		id := core.UnitID{Node: "local", Provider: "process", Name: n}
		if err := e.app.Alerts.Signal(ctx, core.AlertSignal{Fingerprint: "unit_down|" + id.String(), RuleID: "unit_down", Unit: id,
			Target: id.String(), Active: true, Summary: "test"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.app.Alerts.Signal(ctx, core.AlertSignal{Fingerprint: "disk_usage|/", RuleID: "disk_usage", Target: "/", Active: true, Summary: "test"}); err != nil {
		t.Fatal(err)
	}
	_, secret, err := e.app.Auth.CreateToken(ctx, auth.TokenRequest{Name: "one", Statements: []core.Statement{{
		Permissions: []core.Permission{core.PermAlertsRead}, Resources: core.Resources{Units: []string{"local/process/a"}}, Effect: core.EffectAllow}}})
	if err != nil {
		t.Fatal(err)
	}
	r := e.client(secret).do("GET", "/alerts?state=active", nil, nil)
	items, _ := r.body["items"].([]any)
	if r.status != 200 || len(items) != 1 || items[0].(map[string]any)["unit"] != "local/process/a" {
		t.Fatalf("scoped token sees %s", r.raw)
	}
	seen := map[string]bool{}
	for _, it := range reader.do("GET", "/alerts?state=active", nil, nil).body["items"].([]any) {
		seen[it.(map[string]any)["target"].(string)] = true
	}
	if !seen["local/process/a"] || !seen["local/process/b"] || !seen["/"] {
		t.Fatalf("unrestricted alerts:read sees all: %v", seen)
	}

	acker := mk(core.PermAlertsRead, core.PermAlertsAck)
	if r := acker.do("POST", "/silences", map[string]any{"match": map[string]any{"units": []string{"local/process/a"}, "rules": []string{"unit_down"}}, "duration": "1h"}, nil); r.status != 201 {
		t.Fatalf("alerts:ack silences: %d %s", r.status, r.raw)
	}
	// Every unit of a rule is more than alerts:ack may silence (SPEC-0013 B5).
	if r := acker.do("POST", "/silences", map[string]any{"match": map[string]any{"rules": []string{"unit_down"}}, "duration": "1h"}, nil); r.status != 403 {
		t.Fatalf("alerts:ack silenced a whole rule: %d %s", r.status, r.raw)
	}
}
