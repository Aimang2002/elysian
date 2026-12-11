package api_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aimang2002/elysian/internal/api"
	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/core"
)

// TestCriticalDiskAudit (SPEC-0013 A5): with less than 256 MiB left on
// the data disk a successful dry run is not audited; refusals, failures
// and real changes still are.
func TestCriticalDiskAudit(t *testing.T) {
	f := filepath.Join(t.TempDir(), "statfs")
	total, avail := uint64(20<<30), uint64(100<<20)
	_ = os.WriteFile(f, []byte(fmt.Sprintf("/ %d %d %d\n", total, total-avail, avail)), 0o600)
	e := newEnv(t, func(c *config.Config) { c.Host.StatfsFile = f })
	if st := e.app.Storage.StorageStatus(); st.Level != core.StorageCritical {
		t.Fatalf("storage %+v", st)
	}
	h := e.app.API.LocalHandler(os.Getuid())
	do := func(method, path, body string) int {
		req := httptest.NewRequest(method, "http://elysian.local/api/v1"+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/yaml")
		}
		req = req.WithContext(api.WithPeerUID(req.Context(), os.Getuid()))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	audits := func() int {
		entries, err := e.app.State.ListAudit(context.Background(), core.AuditQuery{Limit: 200})
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	unit := "apiVersion: ops/v1\nkind: Unit\nmetadata: {name: box}\nspec:\n  provider: process\n  process: {command: [/bin/true]}\n"
	before := audits()
	if code := do("POST", "/units?dry_run=true&reason=check", unit); code != 202 && code != 200 {
		t.Fatalf("dry run: %d", code)
	}
	if n := audits(); n != before {
		t.Fatalf("a successful dry run was audited on a critical disk: %d -> %d", before, n)
	}
	if code := do("POST", "/units/local/process/nope/actions/start?reason=check", ""); code < 400 {
		t.Fatalf("start of a missing unit: %d", code)
	}
	if n := audits(); n != before+1 {
		t.Fatalf("a failure was not audited: %d -> %d", before, n)
	}
	if code := do("POST", "/units?reason=create", unit); code >= 400 {
		t.Fatalf("create: %d", code)
	}
	if n := audits(); n <= before+1 {
		t.Fatalf("a real change was not audited: %d", n)
	}
}
