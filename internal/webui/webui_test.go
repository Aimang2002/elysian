package webui

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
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

func TestContentSecurityPolicyHashesInlineScripts(t *testing.T) {
	const script = "document.documentElement.dataset.theme='dark'"
	page := `<!doctype html><html><head>` +
		`<script>` + script + `</script>` +
		`<script type="module" src="/assets/app.js"></script>` +
		`<script src="/x.js">alert(1)</script>` +
		`</head><body></body></html>`
	h := newHandler(fstest.MapFS{"index.html": {Data: []byte(page)}})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	csp := rec.Header().Get("Content-Security-Policy")

	sum := sha256.Sum256([]byte(script))
	want := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	if !strings.Contains(csp, "script-src 'self' "+want+";") {
		t.Fatalf("the inline script's hash is missing from %q (want %s)", csp, want)
	}
	if strings.Count(csp, "sha256-") != 1 {
		t.Fatalf("only the inline script may be hashed, not scripts with a src: %q", csp)
	}
	if i := strings.Index(csp, "script-src"); strings.Contains(csp[i:strings.Index(csp[i:], ";")+i], "unsafe-inline") {
		t.Fatalf("scripts must never allow unsafe-inline: %q", csp)
	}
	for _, must := range []string{"default-src 'self'", "font-src 'self'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, must) {
			t.Errorf("%q lacks %s", csp, must)
		}
	}
}

func TestContentSecurityPolicyWithoutInlineScripts(t *testing.T) {
	csp := contentSecurityPolicy([]byte(`<script type="module" src="/a.js"></script>`))
	if strings.Contains(csp, "sha256-") || !strings.Contains(csp, "script-src 'self';") {
		t.Fatalf("%q", csp)
	}
}
