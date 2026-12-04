package api

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

// TestAllowlistSummary: a flood of refused requests is one log line a
// minute with the count and a few of the addresses.
func TestAllowlistSummary(t *testing.T) {
	var logs bytes.Buffer
	s := &Server{log: slog.New(slog.NewTextHandler(&logs, nil)), unauth: make(chan struct{}, 1),
		allowlist: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}}
	reached := 0
	h := s.withAllowlist(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached++ }))
	for i := 0; i < 1000; i++ {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = "198.51.100." + []string{"1", "2", "3", "4", "5", "6", "7"}[i%7] + ":1000"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || w.Body.Len() != 0 {
			t.Fatalf("%d %q", w.Code, w.Body.String())
		}
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "[::ffff:192.0.2.9]:1000"
	h.ServeHTTP(httptest.NewRecorder(), r)
	if reached != 1 {
		t.Fatalf("reached the handler %d times", reached)
	}
	if logs.Len() != 0 {
		t.Fatalf("logged per request: %s", logs.String())
	}
	s.logRefusals()
	out := logs.String()
	if strings.Count(out, "\n") != 1 || !strings.Contains(out, "count=1000") ||
		!strings.Contains(out, "addresses=198.51.100.1,198.51.100.2,198.51.100.3,198.51.100.4,198.51.100.5") {
		t.Fatalf("summary: %s", out)
	}
	logs.Reset()
	s.logRefusals()
	if logs.Len() != 0 {
		t.Fatalf("summary without refusals: %s", logs.String())
	}
}
