package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPlaceholderAndFallback(t *testing.T) {
	h := Handler()
	for _, p := range []string{"/", "/units/local/process/x", "/.keep", "/../etc/passwd"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Operations") || rec.Header().Get("X-Frame-Options") != "DENY" {
			t.Errorf("%s: %d %q", p, rec.Code, rec.Body.String()[:40])
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatal(rec.Code)
	}
}
