package api_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

func groupNames(r resp) []string {
	var out []string
	for _, it := range r.body["items"].([]any) {
		g := it.(map[string]any)
		name := g["name"].(string)
		if g["defined"] == false && name != "" {
			name += "?"
		}
		out = append(out, name)
	}
	return out
}

func TestGroupsAPI(t *testing.T) {
	e := newEnv(t, nil)
	// A person: tokens cannot define what a unit executes (SPEC-0012).
	admin := e.admin()
	op := e.client(e.token(core.ScopeOperate, core.TokenKindToken))
	ro := e.client(e.token(core.ScopeRead, core.TokenKindToken))

	if r := op.do("PUT", "/groups/bot", map[string]any{"metadata": map[string]any{"title": "机器人"}, "spec": map[string]any{"order": 20}}, nil); r.status != 200 || r.body["kind"] != "Group" {
		t.Fatalf("put bot: %d %s", r.status, r.raw)
	}
	if r := op.do("PUT", "/groups/web", map[string]any{"spec": map[string]any{"order": 10, "description": "网站"}}, nil); r.status != 200 {
		t.Fatalf("put web: %d %s", r.status, r.raw)
	}
	if r := op.do("PUT", "/groups/empty", map[string]any{"spec": map[string]any{"order": 30}}, nil); r.status != 200 {
		t.Fatalf("put empty: %d %s", r.status, r.raw)
	}
	if r := ro.do("PUT", "/groups/x", map[string]any{}, nil); r.status != 403 {
		t.Fatalf("read-only token wrote a group: %d", r.status)
	}
	if r := op.do("PUT", "/groups/Bad_Name", map[string]any{}, nil); r.status != 422 {
		t.Fatalf("bad name: %d %s", r.status, r.raw)
	}
	if r := op.do("PUT", "/groups/bot", map[string]any{"metadata": map[string]any{"name": "other"}}, nil); r.status != 422 {
		t.Fatalf("name mismatch: %d %s", r.status, r.raw)
	}
	// Units: one in a defined group, one in an undefined group, one ungrouped.
	inBot := strings.Replace(unitYAML(t, "inbot", false, ""), "group: g", "group: bot", 1)
	undefined := unitYAML(t, "ing", false, "")
	none := strings.Replace(unitYAML(t, "loose", false, ""), ", group: g", "", 1)
	for _, body := range []string{inBot, undefined, none} {
		admin.submit("POST", "/units", body, nil)
	}
	before, _ := os.ReadFile(filepath.Join(e.home, "units.d", "inbot.yaml"))

	r := ro.do("GET", "/groups", nil, nil)
	if got := strings.Join(groupNames(r), ","); got != "web,bot,empty,g?," {
		t.Fatalf("order %q (%s)", got, r.raw)
	}
	bot := r.body["items"].([]any)[1].(map[string]any)
	if bot["title"] != "机器人" || bot["counts"].(map[string]any)["total"].(float64) != 1 {
		t.Fatalf("bot %v", bot)
	}
	if ov := ro.do("GET", "/overview", nil, nil); len(ov.body["groups"].([]any)) != 5 {
		t.Fatalf("overview groups %s", ov.raw)
	}

	if r := op.do("DELETE", "/groups/bot", nil, nil); r.status != 204 {
		t.Fatalf("delete: %d %s", r.status, r.raw)
	}
	if r := op.do("DELETE", "/groups/bot", nil, nil); r.status != 404 {
		t.Fatalf("second delete: %d", r.status)
	}
	after, _ := os.ReadFile(filepath.Join(e.home, "units.d", "inbot.yaml"))
	if string(before) != string(after) {
		t.Fatal("deleting a group changed a unit file")
	}
	if got := strings.Join(groupNames(ro.do("GET", "/groups", nil, nil)), ","); got != "web,empty,bot?,g?," {
		t.Fatalf("after delete %q", got)
	}
	// A broken hand-written group file shows up as a spec problem.
	_ = os.WriteFile(filepath.Join(e.home, "groups.d", "ai.yaml"), []byte("kind: Group\nmetadata: {name: ai}\nspec: {ordr: 1}\n"), 0o600)
	ov := ro.do("GET", "/overview", nil, nil)
	if !strings.Contains(string(ov.raw), `"file":"groups.d/ai.yaml"`) {
		t.Fatalf("group problem not reported: %s", ov.raw)
	}
}

func TestBatchPartialFailureOverAPI(t *testing.T) {
	e := newEnv(t, nil)
	// A person: tokens cannot define what a unit executes (SPEC-0012).
	admin := e.admin()
	broken := "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: broken}\nspec:\n  provider: process\n  process: {command: [/nonexistent/ops-test-binary]}\n"
	admin.submit("POST", "/units", broken, nil)
	admin.submit("POST", "/units", unitYAML(t, "dep", false, "  depends_on: [broken]\n"), nil)
	admin.submit("POST", "/units", unitYAML(t, "solo", false, ""), nil)
	body := map[string]any{"action": "start", "targets": map[string]any{"ids": []string{"broken", "dep", "solo"}}}
	dry := admin.do("POST", "/actions/batch?dry_run=true", body, nil)
	layers := dry.body["plan"].(map[string]any)["layers"].([]any)
	if dry.status != 202 || dry.body["state"] != "planned" || len(layers) != 2 {
		t.Fatalf("dry run %d %s", dry.status, dry.raw)
	}
	job := admin.submit("POST", "/actions/batch", body, nil)
	sum := job["summary"].(map[string]any)
	if job["state"] != "failed" || sum["succeeded"].(float64) != 1 || sum["failed"].(float64) != 1 || sum["skipped"].(float64) != 1 {
		t.Fatalf("job %v", job)
	}
	for _, s := range job["steps"].([]any) {
		st := s.(map[string]any)
		if strings.HasSuffix(st["unit"].(string), "/dep") {
			if st["state"] != "skipped" || st["skip_code"] != "dependency_failed" || st["skip_params"].(map[string]any)["unit"] != "broken" {
				t.Fatalf("dep step %v", st)
			}
		}
	}
	// A second start of the same set: solo is already running.
	again := admin.do("POST", "/actions/batch?dry_run=true", body, nil)
	if !strings.Contains(string(again.raw), `"skip_code":"already_running"`) {
		t.Fatalf("already running not planned as skipped: %s", again.raw)
	}
}

func TestSimulatedBootRefusedOutsideDevMode(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	r := admin.do("POST", "/dev/simulate-boot", nil, nil)
	if r.status != 501 || r.code() != "unsupported" {
		t.Fatalf("simulate on a non-dev instance: %d %s", r.status, r.raw)
	}
	op := e.client(e.token(core.ScopeOperate, core.TokenKindToken))
	if r := op.do("POST", "/dev/simulate-boot", nil, nil); r.status != 403 {
		t.Fatalf("operator: %d", r.status)
	}
	ov := admin.do("GET", "/overview", nil, nil)
	if ov.body["dev_mode"] != false {
		t.Fatalf("dev_mode %v", ov.body["dev_mode"])
	}
	boot := ov.body["boot"].(map[string]any)
	got := admin.do("GET", "/boots/"+boot["id"].(string), nil, nil)
	if got.status != 200 || got.body["id"] != boot["id"] {
		t.Fatalf("get boot %d %s", got.status, got.raw)
	}
	if r := admin.do("GET", "/boots/nope", nil, nil); r.status != 404 {
		t.Fatalf("missing boot %d", r.status)
	}
}

func fieldCodes(r resp) map[string]string {
	out := map[string]string{}
	details, _ := r.body["error"].(map[string]any)["details"].(map[string]any)
	fields, _ := details["fields"].([]any)
	for _, f := range fields {
		m := f.(map[string]any)
		code, _ := m["code"].(string)
		out[m["field"].(string)] = code
	}
	return out
}

func TestPreflightReportsEveryError(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	yamlBody := "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: Bad_Name}\nspec:\n  provider: process\n  enabeld: true\n  process: {comand: [/bin/true]}\n"
	jsonBody := map[string]any{"apiVersion": "ops/v1", "kind": "Unit", "metadata": map[string]any{"name": "Bad_Name"},
		"spec": map[string]any{"provider": "process", "enabeld": true, "process": map[string]any{"comand": []string{"/bin/true"}}}}
	for name, body := range map[string]any{"yaml": yamlBody, "json": jsonBody} {
		r := admin.do("POST", "/units?dry_run=true", body, nil)
		got := fieldCodes(r)
		want := map[string]string{"metadata.name": "invalid_name", "spec.enabeld": "unknown_field",
			"spec.process.comand": "unknown_field", "spec.process.command": "required"}
		for f, c := range want {
			if got[f] != c {
				t.Errorf("%s: field %s: got %q want %q (all: %v; %s)", name, f, got[f], c, got, r.raw)
			}
		}
	}
	// The same document edited by hand lists the same problems.
	if err := os.WriteFile(filepath.Join(e.home, "units.d", "bad.yaml"), []byte(yamlBody), 0o640); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		ov := admin.do("GET", "/overview", nil, nil)
		raw := string(ov.raw)
		if strings.Contains(raw, `"field":"spec.process.command"`) && strings.Contains(raw, `"field":"spec.process.comand"`) &&
			strings.Contains(raw, `"field":"metadata.name"`) && strings.Contains(raw, `"field":"spec.enabeld"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("hand-edited file does not list every problem: %s", raw)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
