package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/app"
	"github.com/Aimang2002/elysian/internal/core"
)

// records counts the audit entries and the auth.failed events.
func records(t *testing.T, e *env) (audit, failed int) {
	t.Helper()
	ctx := context.Background()
	// The recorder writes events asynchronously; let it catch up.
	time.Sleep(300 * time.Millisecond)
	a, err := e.app.State.CountAudit(ctx, core.AuditQuery{})
	if err != nil {
		t.Fatal(err)
	}
	f, err := e.app.State.CountEvents(ctx, core.EventQuery{Types: []core.EventType{core.EventAuthFailed}})
	if err != nil {
		t.Fatal(err)
	}
	return a, f
}

// TestLoginCannotFillTheDisk is SPEC-0012 H-02 at the API: 8 logins with
// a 900 KB username are refused with 413 and leave no record; a body just
// under 8 KiB is handled; an invalid username is recorded as
// "<invalid len=N>"; once the source is locked, 100 more attempts write
// nothing until the lock ends, then one summary with suppressed: 100.
func TestLoginCannotFillTheDisk(t *testing.T) {
	e := newEnvWith(t, nil, func(o *app.Options) { o.LoginLockout = 2 * time.Second })
	c := e.client("")
	a0, f0 := records(t, e)
	huge := map[string]string{"username": strings.Repeat("u", 900<<10), "password": "whatever pw"}
	for i := 0; i < 8; i++ {
		if r := c.do("POST", "/auth/login", huge, nil); r.status != http.StatusRequestEntityTooLarge || r.code() != "payload_too_large" {
			t.Fatalf("900 KB login %d: %d %s", i, r.status, r.raw)
		}
	}
	// Without Content-Length (chunked) too.
	body, _ := json.Marshal(huge)
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/auth/login", struct{ *bytes.Reader }{bytes.NewReader(body)})
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("chunked 900 KB login: %d", res.StatusCode)
	}
	if a, f := records(t, e); a != a0 || f != f0 {
		t.Fatalf("413 logins left records: audit %d -> %d, auth.failed %d -> %d", a0, a, f0, f)
	}
	// Just under the limit: handled, and the name is not written out.
	long := map[string]string{"username": strings.Repeat("v", 8000), "password": "whatever pw"}
	if r := c.do("POST", "/auth/login", long, nil); r.status != http.StatusUnauthorized {
		t.Fatalf("8000-byte username: %d %s", r.status, r.raw)
	}
	// An invalid name of a few bytes is recorded by its length only.
	if r := c.do("POST", "/auth/login", map[string]string{"username": "Admin!", "password": "whatever pw"}, nil); r.status != http.StatusUnauthorized {
		t.Fatalf("invalid name: %d %s", r.status, r.raw)
	}
	ctx := context.Background()
	time.Sleep(300 * time.Millisecond)
	entries, _ := e.app.State.ListAudit(ctx, core.AuditQuery{Limit: 2})
	if len(entries) != 2 || entries[0].Principal.Name != "<invalid len=6>" || entries[1].Principal.Name != "<invalid len=8000>" {
		t.Fatalf("audit names %+v", entries)
	}
	evs, _ := e.app.State.ListEvents(ctx, core.EventQuery{Types: []core.EventType{core.EventAuthFailed}})
	for _, ev := range evs {
		if n, _ := ev.Data["username"].(string); strings.Contains(n, "vvvv") || strings.Contains(n, "Admin") {
			t.Fatalf("raw username in an event: %.60s", n)
		}
	}
	// Three more failures lock the source (5 in all); they are recorded.
	for i := 0; i < 3; i++ {
		c.login("admin", "wrong password!")
	}
	a1, f1 := records(t, e)
	if a1 != a0+5 || f1 != f0+5 {
		t.Fatalf("failures before the lock: audit %d -> %d, auth.failed %d -> %d", a0, a1, f0, f1)
	}
	// 100 attempts while locked: refused, nothing written.
	for i := 0; i < 100; i++ {
		if r := c.login("admin", adminPassword); r.code() != "login_locked" {
			t.Fatalf("attempt %d while locked: %d %s", i, r.status, r.raw)
		}
	}
	if a, f := records(t, e); a != a1 || f != f1 {
		t.Fatalf("locked attempts were written: audit %d -> %d, auth.failed %d -> %d", a1, a, f1, f)
	}
	// The lock ends: one summary of the 100 (the panel looks every 30 s;
	// the test asks at once).
	time.Sleep(2100 * time.Millisecond)
	e.app.API.FlushLoginSummaries(ctx)
	if a, f := records(t, e); a != a1+1 || f != f1+1 {
		t.Fatalf("summary: audit %d -> %d, auth.failed %d -> %d", a1, a, f1, f)
	}
	last, _ := e.app.State.ListAudit(ctx, core.AuditQuery{Limit: 1})
	if last[0].Action != "auth.login" || last[0].Result != "suppressed" || last[0].Details["suppressed"] != float64(100) || last[0].Principal.Name != "admin" {
		t.Fatalf("summary audit %+v", last[0])
	}
	evs, _ = e.app.State.ListEvents(ctx, core.EventQuery{Types: []core.EventType{core.EventAuthFailed}})
	if got := evs[len(evs)-1].Data; got["suppressed"] != float64(100) || got["locked"] != true {
		t.Fatalf("summary event %v", got)
	}
	// Asked again: nothing more.
	e.app.API.FlushLoginSummaries(ctx)
	if a, f := records(t, e); a != a1+1 || f != f1+1 {
		t.Fatalf("summary written twice: audit %d, auth.failed %d", a, f)
	}
	// The source may log in again.
	if r := c.login("admin", adminPassword); r.status != http.StatusOK {
		t.Fatalf("login after the lock: %d %s", r.status, r.raw)
	}
}
