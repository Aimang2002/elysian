package api_test

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Aimang2002/elysian/internal/core"
)

const schemaFixture = "../../web/src/test/fixtures/schemas.json"

// TestFrontendSchemaFixture keeps the schemas the frontend tests render
// identical to what the API serves. Regenerate with
// ELYSIAN_UPDATE_FIXTURES=1 go test ./internal/api -run TestFrontendSchemaFixture
// (or make web-fixtures).
func TestFrontendSchemaFixture(t *testing.T) {
	e := newEnv(t, nil)
	c := e.client(e.token(core.ScopeRead, core.TokenKindToken))
	schema := c.do("GET", "/schemas/unit", nil, nil)
	providers := c.do("GET", "/providers", nil, nil)
	doc := map[string]any{"unit_schema": schema.body["schema"], "providers": providers.body["items"]}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("ELYSIAN_UPDATE_FIXTURES") == "1" {
		if err := os.WriteFile(schemaFixture, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	cur, err := os.ReadFile(schemaFixture)
	if err != nil || !bytes.Equal(cur, buf.Bytes()) {
		t.Fatalf("%s is stale: run make web-fixtures", schemaFixture)
	}
}

// TestFrontendSubscribesToEveryEvent: an EventSource only delivers the
// named events it listens to, so the frontend's list must name them all.
func TestFrontendSubscribesToEveryEvent(t *testing.T) {
	src, err := os.ReadFile("../../web/src/sse/eventStream.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range core.EventTypes {
		if !strings.Contains(string(src), "'"+string(typ)+"'") {
			t.Errorf("web/src/sse/eventStream.ts EVENT_TYPES lacks %q", typ)
		}
	}
}

// TestTimelineLabelsEveryEvent: the unit timeline never shows a raw event
// type, so the frontend has a label for each (eventTypes in zh-CN, dots
// written as underscores).
func TestTimelineLabelsEveryEvent(t *testing.T) {
	src, err := os.ReadFile("../../web/src/i18n/zh-CN.ts")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	start := strings.Index(text, "\n  eventTypes: {")
	if start < 0 {
		t.Fatal("zh-CN.ts has no eventTypes block")
	}
	end := strings.Index(text[start:], "\n  },")
	block := text[start : start+end]
	for _, typ := range core.EventTypes {
		key := strings.ReplaceAll(string(typ), ".", "_")
		if !strings.Contains(block, "\n    "+key+":") {
			t.Errorf("zh-CN.ts eventTypes lacks a label for %q (key %s)", typ, key)
		}
	}
}

// TestJobsLabelEveryAction: the jobs list and the job page never show a raw
// action name as the action, so the frontend has a translated name for each
// (jobs.actions in zh-CN, dots written as underscores).
func TestJobsLabelEveryAction(t *testing.T) {
	src, err := os.ReadFile("../../web/src/i18n/zh-CN.ts")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	start := strings.Index(text, "\n    actions: {")
	if start < 0 {
		t.Fatal("zh-CN.ts has no jobs.actions block")
	}
	end := strings.Index(text[start:], "\n    },")
	block := text[start : start+end]
	for _, a := range core.AllActions() {
		key := strings.ReplaceAll(string(a), ".", "_")
		if !strings.Contains(block, "\n      "+key+":") {
			t.Errorf("zh-CN.ts jobs.actions lacks a label for %q (key %s)", a, key)
		}
	}
}
