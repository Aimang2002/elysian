// Package httpgzip is the small amount of gzip the HTTP side needs: whether
// a request accepts it, and a handler wrapper that compresses responses
// (SPEC-0020). Only responses without secrets are compressed, so a
// compression-length attack (BREACH) has nothing to guess.
package httpgzip

import (
	"compress/gzip"
	"net/http"
	"strconv"
	"strings"
)

// Accepts reports whether the request accepts gzip; a q of 0 refuses it.
func Accepts(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		coding, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(coding), "gzip") {
			continue
		}
		q, ok := strings.CutPrefix(strings.ReplaceAll(params, " ", ""), "q=")
		if !ok {
			return true
		}
		v, err := strconv.ParseFloat(q, 64)
		return err == nil && v > 0
	}
	return false
}

// Handler gzips the responses of h for requests that accept it.
func Handler(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept-Encoding")
		if !Accepts(r) || r.Method == http.MethodHead {
			h.ServeHTTP(w, r)
			return
		}
		gw := &writer{ResponseWriter: w}
		defer gw.close()
		h.ServeHTTP(gw, r)
	})
}

// writer compresses the body. The gzip stream starts with the header, so
// a response without a body (204, 304) stays uncompressed.
type writer struct {
	http.ResponseWriter
	zw     *gzip.Writer
	status int
}

func (g *writer) WriteHeader(code int) {
	if g.status != 0 {
		return
	}
	g.status = code
	if code >= 200 && code != http.StatusNoContent && code != http.StatusNotModified {
		hd := g.Header()
		hd.Del("Content-Length")
		hd.Set("Content-Encoding", "gzip")
		g.zw, _ = gzip.NewWriterLevel(g.ResponseWriter, gzip.DefaultCompression)
	}
	g.ResponseWriter.WriteHeader(code)
}

func (g *writer) Write(b []byte) (int, error) {
	if g.status == 0 {
		g.WriteHeader(http.StatusOK)
	}
	if g.zw == nil {
		return g.ResponseWriter.Write(b)
	}
	return g.zw.Write(b)
}

func (g *writer) close() {
	if g.zw != nil {
		_ = g.zw.Close()
	}
}

// Unwrap lets http.ResponseController and the secret filter reach the
// underlying writer.
func (g *writer) Unwrap() http.ResponseWriter { return g.ResponseWriter }
