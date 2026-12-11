package probe

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// bannerServer answers every connection with text that is not HTTP (an
// SSH banner, say) after reading the request line.
func bannerServer(t *testing.T, banner string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = bufio.NewReader(c).ReadString('\n')
				_, _ = c.Write([]byte(banner))
			}()
		}
	}()
	return ln.Addr().String()
}

// TestChecksDoNotReturnContent is SPEC-0013 B2.3: a health check and an
// access check report up or down, the status code and the kind of failure,
// never what the other side answered.
func TestChecksDoNotReturnContent(t *testing.T) {
	const secret = "internal-only-9f3a"
	addr := bannerServer(t, "SSH-2.0-OpenSSH_"+secret+"\r\nmore "+secret+"\r\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fail":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("stack trace " + secret))
		case "/page":
			_, _ = w.Write([]byte("<html>" + secret + "</html>"))
		case "/frp":
			_, _ = w.Write([]byte(`{"tcp":[{"name":"ssh","status":"running"},{"name":"` + secret + ` <script>","status":"down"}]}`))
		}
	}))
	defer srv.Close()
	f := HTTP{clock: core.SystemClock{}}
	for _, cfg := range []map[string]any{
		{"url": "http://" + addr + "/"},
		{"url": srv.URL + "/fail"},
		{"url": srv.URL + "/page", "body_contains": "nope"},
	} {
		r := runCheck(t, f, hs("http", cfg), 2*time.Second)
		if r.OK || r.Message == "" || strings.Contains(r.Message, secret) || strings.Contains(r.Message, "SSH") {
			t.Errorf("%v: %+v", cfg, r)
		}
	}
	if r := runCheck(t, f, hs("http", map[string]any{"url": srv.URL + "/fail"}), 2*time.Second); r.Message != "unexpected status 500" {
		t.Errorf("status message %q", r.Message)
	}
	if r := runCheck(t, f, hs("http", map[string]any{"url": "http://" + addr + "/"}), 2*time.Second); r.Message != "no valid HTTP answer" {
		t.Errorf("banner message %q", r.Message)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, url := range []string{"http://" + addr + "/", srv.URL + "/page", srv.URL + "/fail"} {
		_, err := CheckAccess(ctx, core.AccessCheck{HTTP: url, Expect: "frp_all_running"}, nil)
		if err == nil || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "SSH") {
			t.Errorf("access check %s: %v", url, err)
		}
	}
	res, err := CheckAccess(ctx, core.AccessCheck{HTTP: srv.URL + "/frp", Expect: "frp_all_running"}, nil)
	if err == nil || len(res.Down) != 1 || res.Down[0] != "?" || strings.Contains(err.Error(), secret) {
		t.Errorf("access check names: %+v %v", res, err)
	}
}
