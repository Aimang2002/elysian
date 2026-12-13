package httpgzip

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAccepts(t *testing.T) {
	for enc, want := range map[string]bool{
		"": false, "gzip": true, "br, gzip": true, "GZIP;q=0.5": true, "gzip;q=0": false,
		"gzip; q=0.0": false, "deflate": false, "gzipx": false, "gzip;q=bad": false,
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Accept-Encoding", enc)
		if got := Accepts(r); got != want {
			t.Errorf("%q: %v", enc, got)
		}
	}
}

func TestHandler(t *testing.T) {
	body := strings.Repeat(`{"t":1700000000,"v":0.25},`, 500)
	h := Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/empty" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Length", "999")
		_, _ = io.WriteString(w, body)
	}))
	do := func(p, enc string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, p, nil)
		r.Header.Set("Accept-Encoding", enc)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}

	rec := do("/", "gzip")
	if rec.Header().Get("Content-Encoding") != "gzip" || rec.Header().Get("Content-Length") != "" || rec.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("headers %v", rec.Header())
	}
	if rec.Body.Len() >= len(body)/4 {
		t.Fatalf("%d bytes for %d", rec.Body.Len(), len(body))
	}
	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := io.ReadAll(zr); string(got) != body {
		t.Fatal("body differs")
	}

	if rec := do("/", ""); rec.Header().Get("Content-Encoding") != "" || rec.Body.String() != body {
		t.Fatalf("plain: %v", rec.Header())
	}
	if rec := do("/empty", "gzip"); rec.Code != 204 || rec.Header().Get("Content-Encoding") != "" || rec.Body.Len() != 0 {
		t.Fatalf("204: %v %d", rec.Header(), rec.Body.Len())
	}
}
