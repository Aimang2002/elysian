// Package webui serves the embedded frontend. The production build of web/
// (WP3) is written into internal/webui/dist by `make web` and embedded at
// compile time; until then a placeholder page is served. Paths that are not
// files fall back to index.html so the single-page app can route them.
package webui

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/Aimang2002/elysian/internal/httpgzip"
)

//go:embed all:dist
var dist embed.FS

//go:embed placeholder.html
var placeholder []byte

// Handler serves the embedded build with SPA fallback.
func Handler() http.Handler {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // the embed directive guarantees the directory
	}
	return newHandler(sub)
}

func newHandler(files fs.FS) handler {
	h := handler{files: files, gz: precompress(files)}
	h.csp = contentSecurityPolicy(h.index())
	return h
}

type handler struct {
	files fs.FS
	// csp is the Content-Security-Policy header, computed once from the
	// served index.html.
	csp string
	// gz holds the gzip form of each compressible file, made once at
	// start: memory for CPU, so no request compresses anything.
	gz map[string][]byte
}

// compressible lists the text types worth compressing; images other than
// SVG and fonts are compressed already.
var compressible = map[string]bool{".js": true, ".css": true, ".svg": true, ".html": true, ".json": true, ".txt": true}

// precompress gzips every compressible file of at least 1 KiB whose
// compressed form is smaller.
func precompress(files fs.FS) map[string][]byte {
	out := map[string][]byte{}
	_ = fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !compressible[path.Ext(name)] {
			return nil
		}
		raw, err := fs.ReadFile(files, name)
		if err != nil || len(raw) < 1024 {
			return nil
		}
		var b bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
		_, _ = zw.Write(raw)
		_ = zw.Close()
		if b.Len() < len(raw) {
			out[name] = b.Bytes()
		}
		return nil
	})
	return out
}

// inlineScript matches classic inline scripts (no src attribute) of an HTML
// page. The theme script in index.html is the only one the app ships.
var inlineScript = regexp.MustCompile(`(?is)<script(?:\s[^>]*)?>(.*?)</script>`)
var srcAttr = regexp.MustCompile(`(?i)\ssrc\s*=`)

// contentSecurityPolicy builds the page's CSP. Scripts come from the page's
// own origin only, plus the inline scripts that index.html actually
// contains, allowed by their SHA-256 hash: the script that sets the theme
// before the first paint cannot be a file without a flash, and
// 'unsafe-inline' is never allowed for scripts.
func contentSecurityPolicy(index []byte) string {
	script := "script-src 'self'"
	for _, m := range inlineScript.FindAllSubmatch(index, -1) {
		tag := m[0][:bytes.IndexByte(m[0], '>')]
		if srcAttr.Match(tag) {
			continue
		}
		sum := sha256.Sum256(m[1])
		script += " 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	return "default-src 'self'; " + script + "; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'"
}

func (h handler) index() []byte {
	b, err := fs.ReadFile(h.files, "index.html")
	if err != nil {
		return placeholder
	}
	return b
}

func (h handler) setHeaders(w http.ResponseWriter) {
	hd := w.Header()
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("X-Frame-Options", "DENY")
	hd.Set("Referrer-Policy", "same-origin")
	hd.Set("Content-Security-Policy", h.csp)
}

func (h handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h.setHeaders(w)
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name != "" && name != "index.html" && !strings.HasPrefix(name, ".") {
		if f, err := h.files.Open(name); err == nil {
			st, err := f.Stat()
			_ = f.Close()
			if err == nil && !st.IsDir() {
				if strings.HasPrefix(name, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				if z, ok := h.gz[name]; ok {
					w.Header().Add("Vary", "Accept-Encoding")
					if httpgzip.Accepts(r) {
						w.Header().Set("Content-Encoding", "gzip")
						http.ServeContent(w, r, name, st.ModTime(), bytes.NewReader(z))
						return
					}
				}
				http.ServeFileFS(w, r, h.files, name)
				return
			}
		}
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(h.index()))
}
