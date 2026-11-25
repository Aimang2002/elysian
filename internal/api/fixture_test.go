package api_test

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Aimang2002/operations/internal/core"
)

const schemaFixture = "../../web/src/test/fixtures/schemas.json"

// TestFrontendSchemaFixture keeps the schemas the frontend tests render
// identical to what the API serves. Regenerate with
// OPS_UPDATE_FIXTURES=1 go test ./internal/api -run TestFrontendSchemaFixture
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
	if os.Getenv("OPS_UPDATE_FIXTURES") == "1" {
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
