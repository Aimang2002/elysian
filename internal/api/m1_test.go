package api_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

func TestUnitSchemaAndTemplates(t *testing.T) {
	e := newEnv(t, nil)
	ro := e.client(e.token(core.ScopeRead, core.TokenKindToken))
	r := ro.do("GET", "/schemas/unit", nil, nil)
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.raw)
	}
	health := r.body["schema"].(map[string]any)["properties"].(map[string]any)["spec"].(map[string]any)["properties"].(map[string]any)["health"].(map[string]any)["properties"].(map[string]any)
	if enum := health["type"].(map[string]any)["enum"].([]any); len(enum) != 3 {
		t.Fatalf("probe types %v", enum)
	}
	if when := health["port"].(map[string]any)["x-ops-when"].(map[string]any)["type"].([]any); when[0] != "tcp" {
		t.Fatalf("port condition %v", when)
	}
	if health["start_period"] == nil {
		t.Fatal("start_period missing from the schema")
	}
	p := ro.do("GET", "/providers", nil, nil)
	var prov map[string]any
	for _, it := range p.body["items"].([]any) {
		if m := it.(map[string]any); m["kind"] == "process" {
			prov = m
		}
	}
	tpls := prov["templates"].([]any)
	if len(tpls) != 3 || !strings.Contains(string(p.raw), `"x-ops-widget":"args"`) {
		t.Fatalf("templates/annotations missing: %s", p.raw)
	}
}

func fieldSuggestion(r resp, field string) string {
	details, _ := r.body["error"].(map[string]any)["details"].(map[string]any)
	fields, _ := details["fields"].([]any)
	for _, f := range fields {
		m := f.(map[string]any)
		if m["field"] == field {
			s, _ := m["suggestion"].(string)
			return s
		}
	}
	return ""
}

func TestUnknownFieldSuggestionOnBothPaths(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	body := "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: typo}\nspec:\n  provider: process\n  enabeld: true\n  process: {comand: [/bin/true]}\n"
	r := admin.do("POST", "/units?dry_run=true", body, nil)
	if r.status != 422 || fieldSuggestion(r, "spec.process.comand") != "command" || fieldSuggestion(r, "spec.enabeld") != "enabled" {
		t.Fatalf("API path: %d %s", r.status, r.raw)
	}
	// The same file written by hand gives the same field and suggestion.
	if err := os.WriteFile(filepath.Join(e.home, "units.d", "typo.yaml"), []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ov := admin.do("GET", "/overview", nil, nil)
		probs := ov.body["spec_problems"].([]any)
		if len(probs) == 1 {
			errs := probs[0].(map[string]any)["errors"].([]any)
			got := map[string]string{}
			for _, x := range errs {
				m := x.(map[string]any)
				s, _ := m["suggestion"].(string)
				got[m["field"].(string)] = s
				if m["line"] == nil {
					t.Fatalf("no line for %v", m)
				}
			}
			if got["spec.process.comand"] != "command" || got["spec.enabeld"] != "enabled" {
				t.Fatalf("file path: %v", got)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("hand-edited file not reported")
}

func TestPreflightOverAPI(t *testing.T) {
	e := newEnv(t, nil)
	// A person: tokens cannot define what a unit executes (SPEC-0012).
	admin := e.admin()
	body := "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: missing}\nspec:\n  provider: process\n  enabled: true\n  process: {command: [/no/such/program]}\n"
	r := admin.do("POST", "/units?dry_run=true", body, nil)
	if r.status != 202 || r.body["state"] != "planned" {
		t.Fatalf("%d %s", r.status, r.raw)
	}
	pf := r.body["preflight"].(map[string]any)
	w := pf["warnings"].([]any)
	if len(w) != 1 || w[0].(map[string]any)["code"] != "executable_missing" || w[0].(map[string]any)["field"] != "spec.process.command.0" {
		t.Fatalf("warnings %v", w)
	}
	if eff := pf["effects"].([]any); eff[0].(map[string]any)["code"] != "create_and_start" {
		t.Fatalf("effects %v", eff)
	}
	// A warning does not block saving.
	if j := admin.submit("POST", "/units", body, nil); j["state"] != "succeeded" {
		t.Fatalf("save with warning: %v", j)
	}
	// Principals that may not create units learn nothing about files.
	op := e.client(e.token(core.ScopeOperate, core.TokenKindToken))
	if r := op.do("POST", "/units?dry_run=true", strings.Replace(body, "missing", "other", 1), nil); r.status != 403 || strings.Contains(string(r.raw), "executable_missing") {
		t.Fatalf("operate scope dry run: %d %s", r.status, r.raw)
	}
}

func TestBootToggleOverAPI(t *testing.T) {
	e := newEnv(t, nil)
	// A person: tokens cannot define what a unit executes (SPEC-0012).
	admin := e.admin()
	admin.submit("POST", "/units", unitYAML(t, "svc", false, "  protected: true\n"), nil)
	path := "/units/local/process/svc"
	admin.waitUnit(path, func(s map[string]any) bool { return s["phase"] == "stopped" })
	op := e.client(e.token(core.ScopeOperate, core.TokenKindToken))
	if j := op.submit("POST", path+"/actions/enable", map[string]any{"reason": "boot"}, nil); j["state"] != "succeeded" || j["decision"].(map[string]any)["risk"] != "R2" {
		t.Fatalf("enable %v", j)
	}
	u := admin.do("GET", path, nil, nil)
	if u.body["unit"].(map[string]any)["spec"].(map[string]any)["enabled"] != true || u.body["status"].(map[string]any)["phase"] != "stopped" {
		t.Fatalf("enable changed the process or did not save: %s", u.raw)
	}
	j := admin.submit("POST", path+"/actions/start", map[string]any{"enable_boot": true}, nil)
	if j["set_enabled"] != true || j["decision"].(map[string]any)["risk"] != "R2" {
		t.Fatalf("start+enable %v", j)
	}
	admin.waitUnit(path, func(s map[string]any) bool { return s["phase"] == "running" })
	if r := admin.do("POST", path+"/actions/stop", map[string]any{"disable_boot": true}, nil); r.status != 428 {
		t.Fatalf("protected stop without confirm: %d", r.status)
	}
	j = admin.submit("POST", path+"/actions/stop", map[string]any{"disable_boot": true, "confirm": "svc"}, nil)
	if j["set_enabled"] != false {
		t.Fatalf("stop+disable %v", j)
	}
	st := admin.waitUnit(path, func(s map[string]any) bool { return s["phase"] == "stopped" && s["sync"] == "ok" })
	_ = st
	if r := admin.do("POST", path+"/actions/start", map[string]any{"disable_boot": true}, nil); r.status != 400 {
		t.Fatalf("start with disable_boot: %d", r.status)
	}
	// Save-and-restart of a protected unit needs confirmation too.
	if r := admin.do("PUT", path+"?restart=true", unitYAML(t, "svc", false, "  protected: true\n"), nil); r.status != 428 {
		t.Fatalf("protected save-and-restart without confirm: %d %s", r.status, r.raw)
	}
	if r := admin.do("PUT", path+"?restart=true&confirm=svc", unitYAML(t, "svc", false, "  protected: true\n"), nil); r.status != 202 {
		t.Fatalf("confirmed save-and-restart: %d %s", r.status, r.raw)
	}
}

func TestAuditGroupedByJob(t *testing.T) {
	e := newEnv(t, nil)
	// A person: tokens cannot define what a unit executes (SPEC-0012).
	admin := e.admin()
	j := admin.submit("POST", "/units", unitYAML(t, "svc", false, ""), map[string]string{})
	jobID := j["id"].(string)
	r := admin.do("GET", "/audit/jobs", nil, nil)
	var group map[string]any
	for _, g := range r.body["groups"].([]any) {
		if g.(map[string]any)["job_id"] == jobID {
			group = g.(map[string]any)
		}
	}
	if group == nil || len(group["entries"].([]any)) != 3 || group["action"] != "unit.apply" {
		t.Fatalf("group %v", group)
	}
	one := admin.do("GET", "/audit?job_id="+jobID, nil, nil)
	if len(one.body["items"].([]any)) != 3 {
		t.Fatalf("job filter %s", one.raw)
	}
	// The HTTP request record and the job records may be stored in either
	// order; look at the job's final record.
	var entry map[string]any
	for _, it := range one.body["items"].([]any) {
		if m := it.(map[string]any); m["result"] == "succeeded" {
			entry = m
		}
	}
	if entry == nil || entry["details"].(map[string]any)["spec_after"] == nil {
		t.Fatalf("apply audit lacks spec_after: %v", entry)
	}
}
