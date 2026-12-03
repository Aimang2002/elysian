package api_test

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// SPEC-0010 3.1: offset + total on every paged list, offset and cursor
// never together, limit at most 200, and the old calls unchanged.

// ids of a page's items (or groups).
func pageIDs(t *testing.T, r resp, key string) []string {
	t.Helper()
	if r.status != 200 {
		t.Fatalf("status %d: %s", r.status, r.raw)
	}
	raw, ok := r.body[key].([]any)
	if !ok {
		t.Fatalf("no %s array: %s", key, r.raw)
	}
	out := []string{}
	for _, it := range raw {
		m := it.(map[string]any)
		id := m["id"]
		if id == nil {
			id = fmt.Sprint(m["job_id"], m["first_time"])
		}
		out = append(out, fmt.Sprint(id))
	}
	return out
}

func totalOf(t *testing.T, r resp) int {
	t.Helper()
	n, ok := r.body["total"].(float64)
	if !ok {
		t.Fatalf("no total: %s", r.raw)
	}
	return int(n)
}

func withQuery(path, q string) string {
	if strings.Contains(path, "?") {
		return path + "&" + q
	}
	return path + "?" + q
}

// checkPaging walks a list by cursor and by offset (page size 2) and
// checks both see the same items in the same order, that total is their
// number, the last and out-of-range pages, and the parameter errors.
func checkPaging(t *testing.T, c *client, path, key string, wantMin int) int {
	t.Helper()
	var walk []string
	cur := ""
	for i := 0; ; i++ {
		p := withQuery(path, "limit=2")
		if cur != "" {
			p += "&cursor=" + url.QueryEscape(cur)
		}
		r := c.do("GET", p, nil, nil)
		walk = append(walk, pageIDs(t, r, key)...)
		next, _ := r.body["next_cursor"].(string)
		if next == "" || i > 1000 {
			break
		}
		cur = next
	}
	first := c.do("GET", withQuery(path, "limit=2&offset=0"), nil, nil)
	total := totalOf(t, first)
	if total < wantMin {
		t.Fatalf("%s: total %d, want at least %d", path, total, wantMin)
	}
	if key != "groups" && total != len(walk) {
		t.Fatalf("%s: total %d but the cursor walk saw %d", path, total, len(walk))
	}
	var byOffset []string
	for off := 0; off < total; off += 2 {
		r := c.do("GET", withQuery(path, fmt.Sprintf("limit=2&offset=%d", off)), nil, nil)
		if got := totalOf(t, r); got != total {
			t.Fatalf("%s offset %d: total %d, want %d", path, off, got, total)
		}
		if _, has := r.body["next_cursor"]; has {
			t.Fatalf("%s: next_cursor in an offset page: %s", path, r.raw)
		}
		byOffset = append(byOffset, pageIDs(t, r, key)...)
	}
	if key != "groups" && strings.Join(byOffset, ",") != strings.Join(walk, ",") {
		t.Fatalf("%s: offset pages %v differ from the cursor walk %v", path, byOffset, walk)
	}
	// The last page holds the rest; past the end is empty, total unchanged.
	if total > 0 && key != "groups" {
		last := c.do("GET", withQuery(path, fmt.Sprintf("limit=2&offset=%d", total-1)), nil, nil)
		if ids := pageIDs(t, last, key); len(ids) != 1 || ids[0] != walk[total-1] {
			t.Fatalf("%s: last page %v", path, ids)
		}
	}
	past := c.do("GET", withQuery(path, fmt.Sprintf("limit=2&offset=%d", total+5)), nil, nil)
	if ids := pageIDs(t, past, key); len(ids) != 0 || totalOf(t, past) != total {
		t.Fatalf("%s: past the end %s", path, past.raw)
	}
	for _, bad := range []string{"offset=0&cursor=MQ", "offset=-1", "offset=x", "limit=201", "limit=0"} {
		if r := c.do("GET", withQuery(path, bad), nil, nil); r.status != 400 || r.code() != "invalid_argument" {
			t.Fatalf("%s?%s: %d %s", path, bad, r.status, r.raw)
		}
	}
	if r := c.do("GET", withQuery(path, "limit=200&offset=0"), nil, nil); r.status != 200 {
		t.Fatalf("%s: limit 200 refused: %s", path, r.raw)
	}
	return total
}

func TestPagingOffsetTotal(t *testing.T) {
	e := newEnv(t, nil)
	token := e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
	user := e.client("")
	if r := user.login("admin", adminPassword); r.status != 200 {
		t.Fatalf("login %d", r.status)
	}
	const n = 5
	for i := 0; i < n; i++ {
		if j := user.submit("POST", "/units", unitYAML(t, fmt.Sprintf("svc%d", i), false, ""), nil); j["state"] != "succeeded" {
			t.Fatalf("create: %v", j)
		}
	}
	// More audit records with another principal, for the filters.
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := e.app.State.AppendAudit(ctx, core.AuditEntry{Time: time.Now(), Principal: core.Principal{Kind: core.PrincipalSystem, ID: "pager-test"},
			Action: "test.paging", Result: "ok"}); err != nil {
			t.Fatal(err)
		}
	}

	// Units: the old call (no parameters) is every unit without a cursor.
	all := user.do("GET", "/units", nil, nil)
	if ids := pageIDs(t, all, "items"); len(ids) != n || totalOf(t, all) != n {
		t.Fatalf("units without paging: %s", all.raw)
	}
	if _, has := all.body["next_cursor"]; has {
		t.Fatalf("units without paging have a cursor: %s", all.raw)
	}
	checkPaging(t, user, "/units", "items", n)
	if got := checkPaging(t, user, "/units?q=svc1", "items", 1); got != 1 {
		t.Fatalf("units filtered by q: total %d", got)
	}

	// Jobs: SQL paging for a person, the visible ones for a token.
	jobs := checkPaging(t, user, "/jobs", "items", n)
	if got := checkPaging(t, token, "/jobs", "items", n); got != jobs {
		t.Fatalf("jobs total for a token %d, for a person %d", got, jobs)
	}
	if got := checkPaging(t, user, "/jobs?unit=local/process/svc2", "items", 1); got >= jobs {
		t.Fatalf("jobs of one unit: total %d of %d", got, jobs)
	}
	if got := checkPaging(t, user, "/jobs?state=failed", "items", 0); got != 0 {
		t.Fatalf("failed jobs: %d", got)
	}

	// Audit: total follows the filters.
	audit := checkPaging(t, user, "/audit", "items", n+3)
	if got := checkPaging(t, user, "/audit?principal=pager-test", "items", 3); got != 3 {
		t.Fatalf("audit by principal: %d", got)
	}
	if got := checkPaging(t, user, "/audit?chain=system:pager-test", "items", 3); got != 3 {
		t.Fatalf("audit by chain: %d", got)
	}
	// By job: the page and total count records.
	if got := checkPaging(t, user, "/audit/jobs", "groups", 1); got != audit {
		t.Fatalf("audit by job total %d, records %d", got, audit)
	}

	// A unit's events.
	checkPaging(t, user, "/units/local/process/svc0/events", "items", 1)
	if got := checkPaging(t, user, "/units/local/process/svc0/events?type=no.such.type", "items", 0); got != 0 {
		t.Fatalf("events of an unknown type: %d", got)
	}

	// Boots, alerts, approvals, the inbox.
	checkPaging(t, user, "/boots", "items", 1)
	checkPaging(t, user, "/alerts", "items", 0)
	checkPaging(t, user, "/approvals", "items", 0)
	checkPaging(t, user, "/discovered", "items", 0)
	inbox := user.do("GET", "/discovered", nil, nil)
	if inbox.status != 200 || totalOf(t, inbox) != int(inbox.body["count"].(float64)) {
		t.Fatalf("inbox without paging: %s", inbox.raw)
	}
}

// An alert's timeline: everything without parameters, pages with them.
func TestPagingAlertTimeline(t *testing.T) {
	e := newEnv(t, nil)
	user := e.client("")
	if r := user.login("admin", adminPassword); r.status != 200 {
		t.Fatalf("login %d", r.status)
	}
	// The manager_restarted alert of this start has a timeline.
	var id string
	deadline := time.Now().Add(10 * time.Second)
	for id == "" && time.Now().Before(deadline) {
		r := user.do("GET", "/alerts", nil, nil)
		if items, _ := r.body["items"].([]any); len(items) > 0 {
			id, _ = items[0].(map[string]any)["id"].(string)
		}
		if id == "" {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if id == "" {
		t.Skip("no alert in a fresh manager")
	}
	full := user.do("GET", "/alerts/"+id, nil, nil)
	tl, _ := full.body["timeline"].([]any)
	if full.status != 200 || totalOf(t, full) != len(tl) {
		t.Fatalf("timeline without paging: %s", full.raw)
	}
	if _, has := full.body["next_cursor"]; has {
		t.Fatalf("cursor without paging: %s", full.raw)
	}
	checkPaging(t, user, "/alerts/"+id, "timeline", 1)
}
