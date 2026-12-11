package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Aimang2002/elysian/internal/config"
)

// TestSecurityHeaders is SPEC-0013 C1: the security headers are on every
// response, API and frontend, with or without TLS; HSTS and Secure
// cookies only when browsers reach the panel over HTTPS.
func TestSecurityHeaders(t *testing.T) {
	check := func(t *testing.T, h http.Header, path string) {
		t.Helper()
		for k, v := range map[string]string{"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY",
			"Referrer-Policy": "same-origin", "Cross-Origin-Opener-Policy": "same-origin", "Cross-Origin-Resource-Policy": "same-origin"} {
			if h.Get(k) != v {
				t.Errorf("%s: %s = %q, want %q", path, k, h.Get(k), v)
			}
		}
	}
	e := newEnv(t, nil)
	for _, p := range []string{"/api/v1/healthz", "/api/v1/units", "/api/v1/nope", "/", "/units/local/process/x"} {
		res, err := http.Get(e.srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		check(t, res.Header, p)
		if res.Header.Get("Strict-Transport-Security") != "" {
			t.Errorf("%s: HSTS over plain HTTP without secure_cookies", p)
		}
		csp := res.Header.Get("Content-Security-Policy")
		if strings.HasPrefix(p, "/api/") {
			if csp != "default-src 'none'; frame-ancestors 'none'" || res.Header.Get("Cache-Control") != "no-store" {
				t.Errorf("%s: CSP %q, Cache-Control %q", p, csp, res.Header.Get("Cache-Control"))
			}
		} else if !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
			t.Errorf("%s: frontend CSP %q", p, csp)
		}
	}
	c := e.client("")
	if r := c.login("admin", adminPassword); r.status != 200 {
		t.Fatal(r.raw)
	}
	r := c.do("GET", "/auth/me", nil, nil)
	check(t, r.header, "/auth/me")

	// Behind a TLS proxy (secure_cookies): HSTS and Secure cookies.
	e2 := newEnv(t, func(c *config.Config) { c.HTTP.SecureCookies = true })
	res, err := http.Post(e2.srv.URL+"/api/v1/auth/login", "application/json", strings.NewReader(`{"username":"admin","password":"`+adminPassword+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.Header.Get("Strict-Transport-Security") != "max-age=31536000" {
		t.Fatalf("no HSTS with secure_cookies: %v", res.Header)
	}
	for _, ck := range res.Cookies() {
		if !ck.Secure {
			t.Fatalf("cookie %s not Secure", ck.Name)
		}
	}
}
