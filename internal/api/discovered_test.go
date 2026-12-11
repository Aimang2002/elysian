package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/provider/docker/dockertest"
)

func dockerEnv(t *testing.T) (*env, *dockertest.Server, *client) {
	t.Helper()
	d := dockertest.Start(t)
	dockertest.Seed(d)
	e := newEnv(t, func(c *config.Config) {
		c.Providers = map[string]config.ProviderConfig{"docker": {Socket: d.Socket(), Timeout: core.Duration(2 * time.Second)}}
	})
	return e, d, e.client(e.token(core.ScopeAdmin, core.TokenKindToken))
}

// inbox polls GET /discovered until cond holds.
func (c *client) inbox(query string, what string, cond func(r resp) bool) resp {
	c.e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var r resp
	for time.Now().Before(deadline) {
		r = c.do("GET", "/discovered"+query, nil, nil)
		if r.status == http.StatusOK && cond(r) {
			return r
		}
		time.Sleep(30 * time.Millisecond)
	}
	c.e.t.Fatalf("inbox never %s: %s", what, r.raw)
	return r
}

func names(r resp, key string) []string {
	var out []string
	list, _ := r.body[key].([]any)
	for _, x := range list {
		m := x.(map[string]any)
		out = append(out, m["name"].(string))
	}
	sort.Strings(out)
	return out
}

func has(list []string, n string) bool {
	for _, x := range list {
		if x == n {
			return true
		}
	}
	return false
}

func writeRequests(d *dockertest.Server, from int) []string {
	var out []string
	for _, r := range d.Requests()[from:] {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, r)
		}
	}
	return out
}

func fieldCode(r resp) (string, string) {
	e, _ := r.body["error"].(map[string]any)
	det, _ := e["details"].(map[string]any)
	fs, _ := det["fields"].([]any)
	if len(fs) == 0 {
		return "", ""
	}
	f := fs[0].(map[string]any)
	code, _ := f["code"].(string)
	field, _ := f["field"].(string)
	return field, code
}

// TestInbox covers spec 0003 A9 end to end on the fake daemon: the inbox
// lists every container (exited too) minus adopted and ignored ones;
// adopting is a unit.apply job that sends no write to Docker, derives
// enabled from the restart policy and reports name problems as field
// errors; ignore survives a recreate; unmanaging, renaming, batch jobs
// with partial failure, and the daemon being unavailable.
func TestInbox(t *testing.T) {
	e, d, c := dockerEnv(t)
	all := len(d.Names())
	r := c.inbox("", "complete", func(r resp) bool { return len(names(r, "items")) == all })
	if strings.Contains(string(r.raw), dockertest.Secret) || strings.Contains(string(r.raw), "ELYSIAN_FAKE_SECRET") {
		t.Fatal("the fake secret is in the inbox")
	}
	var backup map[string]any
	for _, x := range r.body["items"].([]any) {
		if m := x.(map[string]any); m["name"] == "Inbox-Backup" {
			backup = m
		}
	}
	if backup["suggested_name"] != "inbox-backup" || backup["phase"] != "exited" ||
		backup["attributes"].(map[string]any)["restart_policy"] != "no" || backup["suggested"].(map[string]any)["enabled"] != false {
		t.Fatalf("Inbox-Backup %v", backup)
	}
	if p := r.body["providers"].([]any)[0].(map[string]any); p["provider"] != "docker" || p["available"] != true || int(p["count"].(float64)) != all {
		t.Fatalf("providers %v", r.body["providers"])
	}

	// A dry run creates nothing; adopting writes nothing to Docker.
	dry := c.do("POST", "/discovered/docker/Inbox-Backup/adopt?dry_run=true", nil, nil)
	if dry.status != http.StatusAccepted || dry.body["state"] != "planned" || dry.body["action"] != "unit.apply" {
		t.Fatalf("dry run %d %s", dry.status, dry.raw)
	}
	before := len(d.Requests())
	j := c.submit("POST", "/discovered/docker/Inbox-Backup/adopt", map[string]any{"reason": "keep an eye on it"}, map[string]string{"Idempotency-Key": "adopt-backup"})
	if j["state"] != "succeeded" || j["action"] != "unit.apply" {
		t.Fatalf("adopt job %v", j)
	}
	// The same key and request give the first response (before any
	// pre-check): the same job, no second unit, no second job audit.
	jobAudit := func() int {
		n := 0
		for _, a := range c.do("GET", "/audit?limit=200", nil, nil).body["items"].([]any) {
			m := a.(map[string]any)
			if m["job_id"] == j["id"] && m["action"] == "unit.apply" {
				n++
			}
		}
		return n
	}
	audits := jobAudit()
	again := c.do("POST", "/discovered/docker/Inbox-Backup/adopt", map[string]any{"reason": "keep an eye on it"}, map[string]string{"Idempotency-Key": "adopt-backup"})
	if again.status != http.StatusAccepted || again.body["id"] != j["id"] {
		t.Fatalf("idempotent retry %d %s", again.status, again.raw)
	}
	if n := jobAudit(); n != audits {
		t.Fatalf("the retry added job audit entries: %d -> %d", audits, n)
	}
	jl := c.do("GET", "/jobs?unit=local/docker/inbox-backup", nil, nil)
	if n := len(jl.body["items"].([]any)); n != 1 {
		t.Fatalf("%d jobs for the adopted unit", n)
	}
	if r := c.do("POST", "/discovered/docker/Inbox-Backup/adopt", map[string]any{"reason": "keep an eye on it", "name": "other"}, map[string]string{"Idempotency-Key": "adopt-backup"}); r.code() != "idempotency_key_reused" {
		t.Fatalf("same key, different request: %d %s", r.status, r.raw)
	}
	// Without a key a second adopt is a conflict naming the unit.
	if r := c.do("POST", "/discovered/docker/Inbox-Backup/adopt", nil, nil); r.status != http.StatusConflict {
		t.Fatalf("second adopt without a key: %d %s", r.status, r.raw)
	}
	c.waitUnit("/units/local/docker/inbox-backup", func(st map[string]any) bool { return st["phase"] == "exited" })
	spec := c.do("GET", "/units/local/docker/inbox-backup", nil, nil).body["unit"].(map[string]any)["spec"].(map[string]any)
	if spec["enabled"] != false || spec["docker"].(map[string]any)["container"] != "Inbox-Backup" {
		t.Fatalf("adopted spec %v", spec)
	}
	if w := writeRequests(d, before); len(w) != 0 {
		t.Fatalf("adopting sent write requests to Docker: %v", w)
	}
	if cnt, _ := d.Get("Inbox-Backup"); cnt.RestartPolicy != "no" || cnt.Status != "exited" {
		t.Fatalf("the container changed: %+v", cnt)
	}
	c.inbox("", "without the adopted container", func(r resp) bool { return !has(names(r, "items"), "Inbox-Backup") })
	audit := c.do("GET", "/audit?limit=50", nil, nil)
	if !strings.Contains(string(audit.raw), `"spec_after"`) || !strings.Contains(string(audit.raw), "Inbox-Backup") {
		t.Fatalf("the audit lacks the adopted spec: %s", audit.raw)
	}

	// Name problems are field errors on metadata.name, never a silent rename.
	dup := c.do("POST", "/discovered/docker/inbox-cache/adopt", map[string]any{"name": "inbox-backup"}, nil)
	if f, code := fieldCode(dup); dup.status != http.StatusUnprocessableEntity || f != "metadata.name" || code != "duplicate" {
		t.Fatalf("duplicate name: %d %s", dup.status, dup.raw)
	}
	bad := c.do("POST", "/discovered/docker/inbox-cache/adopt", map[string]any{"name": "Inbox Cache"}, nil)
	if f, code := fieldCode(bad); bad.status != http.StatusUnprocessableEntity || f != "metadata.name" || code != "invalid_name" {
		t.Fatalf("invalid name: %d %s", bad.status, bad.raw)
	}
	if r := c.do("POST", "/discovered/docker/no-such/adopt", nil, nil); r.status != http.StatusNotFound {
		t.Fatalf("unknown object: %d %s", r.status, r.raw)
	}
	if r := c.do("POST", "/discovered/docker/Inbox-Backup/adopt", map[string]any{"name": "other"}, nil); r.status != http.StatusConflict {
		t.Fatalf("adopting twice: %d %s", r.status, r.raw)
	}

	// Unmanaging puts the container back.
	c.submit("DELETE", "/units/local/docker/inbox-backup", nil, nil)
	c.inbox("", "with the unmanaged container back", func(r resp) bool { return has(names(r, "items"), "Inbox-Backup") })

	// Ignore; recreating with the same name stays ignored; unignore.
	ign := c.submit("POST", "/discovered/docker/inbox-cache/ignore", nil, map[string]string{"Idempotency-Key": "ignore-cache"})
	if r := c.do("POST", "/discovered/docker/inbox-cache/ignore", nil, map[string]string{"Idempotency-Key": "ignore-cache"}); r.status != http.StatusAccepted || r.body["id"] != ign["id"] {
		t.Fatalf("idempotent ignore %d %s", r.status, r.raw)
	}
	r = c.inbox("?include_ignored=true", "without the ignored container", func(r resp) bool {
		return !has(names(r, "items"), "inbox-cache") && has(names(r, "ignored"), "inbox-cache")
	})
	if ig := r.body["ignored"].([]any)[0].(map[string]any); ig["present"] != true || ig["ignored_by"] == "" {
		t.Fatalf("ignored entry %v", ig)
	}
	if r := c.do("POST", "/discovered/docker/inbox-cache/adopt", nil, nil); r.status != http.StatusConflict {
		t.Fatalf("adopting an ignored object: %d %s", r.status, r.raw)
	}
	d.Remove("inbox-cache")
	d.Create(dockertest.Container{Name: "inbox-cache", Image: "redis:8", Status: "running"})
	time.Sleep(500 * time.Millisecond)
	c.inbox("", "still ignoring the recreated container", func(r resp) bool { return !has(names(r, "items"), "inbox-cache") })
	c.submit("POST", "/discovered/docker/inbox-cache/unignore", nil, nil)
	c.inbox("", "with the unignored container", func(r resp) bool { return has(names(r, "items"), "inbox-cache") })
	if r := c.do("POST", "/discovered/docker/inbox-cache/unignore", nil, nil); r.status != http.StatusNotFound {
		t.Fatalf("unignoring what is not ignored: %d %s", r.status, r.raw)
	}

	// A rename: the old name disappears and the new one appears.
	if err := d.Rename("inbox-cache", "inbox-cache2"); err != nil {
		t.Fatal(err)
	}
	c.inbox("", "renamed", func(r resp) bool { n := names(r, "items"); return has(n, "inbox-cache2") && !has(n, "inbox-cache") })

	// Batch adopt: one job, a step per object, partial failure.
	d.Create(dockertest.Container{Name: "B-one", Image: "fake/b:1", Status: "running", RestartPolicy: "always"})
	d.Create(dockertest.Container{Name: "b-two", Image: "fake/b:1", Status: "exited"})
	c.inbox("", "with the new containers", func(r resp) bool { n := names(r, "items"); return has(n, "B-one") && has(n, "b-two") })
	before = len(d.Requests())
	batch := c.submit("POST", "/discovered/adopt", map[string]any{"reason": "batch", "items": []map[string]any{
		{"object": map[string]string{"provider": "docker", "name": "B-one"}},
		{"object": map[string]string{"provider": "docker", "name": "b-two"}, "title": "B two", "group": "tools"},
		{"object": map[string]string{"provider": "docker", "name": "vanished"}},
		{"object": map[string]string{"provider": "docker", "name": "inbox-cache2"}, "name": "b-one"},
	}}, nil)
	sum := batch["summary"].(map[string]any)
	if batch["state"] != "failed" || sum["succeeded"].(float64) != 2 || sum["failed"].(float64) != 2 {
		t.Fatalf("batch %v", batch)
	}
	codes := map[string]string{}
	for _, s := range batch["steps"].([]any) {
		m := s.(map[string]any)
		ec, _ := m["error_code"].(string)
		codes[m["object"].(map[string]any)["name"].(string)] = m["state"].(string) + "/" + ec
	}
	// B-one and inbox-cache2 (named b-one) race for the name: exactly one wins.
	wins := 0
	for _, n := range []string{"B-one", "inbox-cache2"} {
		switch codes[n] {
		case "succeeded/":
			wins++
		case "failed/duplicate":
		default:
			t.Fatalf("step %s: %s", n, codes[n])
		}
	}
	if wins != 1 || codes["b-two"] != "succeeded/" || codes["vanished"] != "failed/not_found" {
		t.Fatalf("steps %v", codes)
	}
	if w := writeRequests(d, before); len(w) != 0 {
		t.Fatalf("batch adopt sent write requests to Docker: %v", w)
	}
	two := c.do("GET", "/units/local/docker/b-two", nil, nil)
	if md := two.body["unit"].(map[string]any)["metadata"].(map[string]any); md["title"] != "B two" || md["group"] != "tools" {
		t.Fatalf("overrides lost: %v", md)
	}

	// Batch ignore.
	ig := c.submit("POST", "/discovered/ignore", map[string]any{"items": []map[string]any{
		{"object": map[string]string{"provider": "docker", "name": "demo-docker-web"}},
		{"object": map[string]string{"provider": "docker", "name": "demo-docker-tty"}},
	}}, nil)
	if ig["state"] != "succeeded" || len(ig["steps"].([]any)) != 2 || ig["action"] != "discovered.ignore" {
		t.Fatalf("batch ignore %v", ig)
	}
	c.inbox("", "without the batch-ignored", func(r resp) bool {
		n := names(r, "items")
		return !has(n, "demo-docker-web") && !has(n, "demo-docker-tty")
	})

	// discovered.changed carries counts only; no secret anywhere.
	evs, _ := e.app.State.ListEvents(context.Background(), core.EventQuery{Types: []core.EventType{core.EventDiscoveredChanged}, Limit: 500})
	if len(evs) == 0 {
		t.Fatal("no discovered.changed event")
	}
	b, _ := json.Marshal(evs)
	if strings.Contains(string(b), dockertest.Secret) || evs[0].Data["count"] == nil {
		t.Fatalf("events %s", b)
	}

	// The daemon goes away: the inbox says why instead of being empty.
	d.Close()
	r = c.inbox("", "unavailable", func(r resp) bool {
		p := r.body["providers"].([]any)[0].(map[string]any)
		return p["available"] == false
	})
	p := r.body["providers"].([]any)[0].(map[string]any)
	if p["reason_code"] != "docker_unavailable" || p["reason_params"].(map[string]any)["cause"] != "socket_missing" {
		t.Fatalf("unavailable provider %v", p)
	}
	if v := fmt.Sprint(d.Violations()); v != "[]" {
		t.Fatalf("requests outside the allowlist: %s", v)
	}
}

// TestAdoptIntentFollowsState: enabled comes from the restart policy, the
// intent from the container's state at adoption, so neither a single nor
// a batch adoption produces a drift (both policies x both states).
func TestAdoptIntentFollowsState(t *testing.T) {
	_, d, c := dockerEnv(t)
	type cs struct {
		name, state, policy string
	}
	var single, batch []cs
	for _, st := range []string{"running", "exited"} {
		for _, pol := range []string{"no", "unless-stopped"} {
			single = append(single, cs{"s-" + st + "-" + pol, st, pol})
			batch = append(batch, cs{"b-" + st + "-" + pol, st, pol})
		}
	}
	for _, x := range append(append([]cs{}, single...), batch...) {
		d.Create(dockertest.Container{Name: x.name, Image: "fake/x:1", Status: x.state, RestartPolicy: x.policy})
	}
	c.inbox("", "with the new containers", func(r resp) bool { return has(names(r, "items"), "b-exited-unless-stopped") })
	for _, x := range single {
		c.submit("POST", "/discovered/docker/"+x.name+"/adopt", nil, nil)
	}
	var items []map[string]any
	for _, x := range batch {
		items = append(items, map[string]any{"object": map[string]string{"provider": "docker", "name": x.name}})
	}
	if j := c.submit("POST", "/discovered/adopt", map[string]any{"items": items}, nil); j["state"] != "succeeded" {
		t.Fatalf("batch %v", j)
	}
	for _, x := range append(append([]cs{}, single...), batch...) {
		// Exited with a boot-on policy is "held" (手动暂停), which is not a
		// drift; everything else is ok.
		wantIntent, wantSync := "stopped", "ok"
		if x.state == "running" {
			wantIntent = "running"
		} else if x.policy != "no" {
			wantSync = "held"
		}
		st := c.waitUnit("/units/local/docker/"+x.name, func(st map[string]any) bool { return st["phase"] != "unknown" })
		v := c.do("GET", "/units/local/docker/"+x.name, nil, nil).body
		enabled := v["unit"].(map[string]any)["spec"].(map[string]any)["enabled"]
		if st["intent"] != wantIntent || st["sync"] != wantSync || st["drift"] != nil || enabled != (x.policy != "no") {
			t.Errorf("%s: intent %v sync %v drift %v enabled %v", x.name, st["intent"], st["sync"], st["drift"], enabled)
		}
	}
}

// TestIdempotentRetriesSkipPreChecks: a retried create or delete with the
// same key returns the first job although the unit now exists (or is
// gone), which the pre-checks would otherwise report.
func TestIdempotentRetriesSkipPreChecks(t *testing.T) {
	e := newEnv(t, nil)
	c := e.admin() // a person: tokens cannot define what a unit executes (SPEC-0012)
	spec := unitYAML(t, "idem", false, "")
	first := c.submit("POST", "/units", spec, map[string]string{"Idempotency-Key": "create-idem"})
	again := c.do("POST", "/units", spec, map[string]string{"Idempotency-Key": "create-idem"})
	if again.status != http.StatusAccepted || again.body["id"] != first["id"] {
		t.Fatalf("create retry %d %s", again.status, again.raw)
	}
	if r := c.do("POST", "/units", spec, nil); r.code() != "already_exists" {
		t.Fatalf("create without a key: %d %s", r.status, r.raw)
	}
	if r := c.do("POST", "/units", unitYAML(t, "idem", true, ""), map[string]string{"Idempotency-Key": "create-idem"}); r.code() != "idempotency_key_reused" {
		t.Fatalf("create, same key, other spec: %d %s", r.status, r.raw)
	}
	del := c.submit("DELETE", "/units/local/process/idem", nil, map[string]string{"Idempotency-Key": "delete-idem"})
	if r := c.do("DELETE", "/units/local/process/idem", nil, map[string]string{"Idempotency-Key": "delete-idem"}); r.status != http.StatusAccepted || r.body["id"] != del["id"] {
		t.Fatalf("delete retry %d %s", r.status, r.raw)
	}
	if r := c.do("DELETE", "/units/local/process/idem", nil, nil); r.code() != "not_found" {
		t.Fatalf("delete without a key: %d %s", r.status, r.raw)
	}
}
