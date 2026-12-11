package app

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/tlscert"
	"github.com/Aimang2002/elysian/internal/tlscert/acmetest"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// writeCert writes a self-signed certificate for 127.0.0.1 with the given
// serial to certFile and keyFile (moved into place) and returns it.
func writeCert(t *testing.T, certFile, keyFile string, serial int64) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "elysian test"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, IsCA: true, BasicConstraintsValid: true,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kd, _ := x509.MarshalPKCS8PrivateKey(key)
	for path, b := range map[string][]byte{certFile: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		keyFile: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd})} {
		if err := os.WriteFile(path+".new", b, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".new", path); err != nil {
			t.Fatal(err)
		}
	}
	c, _ := x509.ParseCertificate(der)
	return c
}

// listenAddr waits for run/http.addr.
func listenAddr(t *testing.T, home string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if b, err := os.ReadFile(filepath.Join(home, "run", "http.addr")); err == nil {
			return strings.TrimSpace(string(b))
		}
		if time.Now().After(deadline) {
			t.Fatal("no run/http.addr")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func httpsClient(roots *x509.CertPool, name string) *http.Client {
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: name}}}
}

// TestOwnHTTPSFromFiles is SPEC-0013 C1: with only tls.cert_file and
// tls.key_file the panel serves HTTPS; a replaced certificate is used
// without a restart; cookies are Secure and responses carry HSTS and the
// security headers; plain HTTP on the port is refused.
func TestOwnHTTPSFromFiles(t *testing.T) {
	home := t.TempDir()
	certDir := t.TempDir()
	cf, kf := filepath.Join(certDir, "panel.crt"), filepath.Join(certDir, "panel.key")
	first := writeCert(t, cf, kf, 101)
	var logs lockedBuf
	h := startOpts(t, home, "boot-1", time.Second, 30*time.Second, false, func(c *config.Config) {
		c.Listen = "127.0.0.1:0"
		c.TLS = config.TLSConfig{CertFile: cf, KeyFile: kf}
	}, func(o *Options) {
		o.DisableHTTP = false
		o.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	})
	base := listenAddr(t, home)
	if !strings.HasPrefix(base, "https://127.0.0.1:") {
		t.Fatalf("http.addr %q", base)
	}
	if _, err := h.app.Auth.CreateUser(context.Background(), "admin", "correct horse battery", core.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(first)
	hc := httpsClient(pool, "")
	res, err := hc.Get(base + "/api/v1/healthz")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Strict-Transport-Security") != "max-age=31536000" ||
		res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Proto != "HTTP/1.1" {
		t.Fatalf("healthz over TLS: %d %s %v", res.StatusCode, res.Proto, res.Header)
	}
	res, err = hc.Post(base+"/api/v1/auth/login", "application/json", strings.NewReader(`{"username":"admin","password":"correct horse battery"}`))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 || len(res.Cookies()) < 2 {
		t.Fatalf("login: %d %v", res.StatusCode, res.Cookies())
	}
	for _, c := range res.Cookies() {
		if !c.Secure {
			t.Fatalf("cookie %s without Secure over the panel's own TLS", c.Name)
		}
	}
	res, err = hc.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Security-Policy"), "script-src 'self'") ||
		res.Header.Get("Strict-Transport-Security") == "" {
		t.Fatalf("frontend over TLS: %d %v", res.StatusCode, res.Header)
	}
	// Plain HTTP to the HTTPS port: refused by the server.
	plain := &http.Client{Timeout: 5 * time.Second}
	if res, err := plain.Get("http://" + strings.TrimPrefix(base, "https://") + "/api/v1/healthz"); err == nil {
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("plain HTTP answered %d %s", res.StatusCode, b)
		}
	}

	// Renewal: new files, no restart.
	second := writeCert(t, cf, kf, 102)
	pool2 := x509.NewCertPool()
	pool2.AddCert(second)
	deadline := time.Now().Add(10 * time.Second)
	for {
		res, err := httpsClient(pool2, "").Get(base + "/api/v1/healthz")
		if err == nil {
			res.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("replaced certificate not served: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(logs.String(), "tls certificate reloaded") {
		t.Fatal("no reload in the log")
	}
}

// TestOwnHTTPSFromACME is SPEC-0013 C1 with a fake CA: the panel obtains
// its certificate through the TLS-ALPN-01 challenge answered by its own
// listener and keeps it under ELYSIAN_HOME/acme (0700, files 0600).
func TestOwnHTTPSFromACME(t *testing.T) {
	home := t.TempDir()
	var addrMu sync.Mutex
	addr := ""
	ca, err := acmetest.New(func(string) string { addrMu.Lock(); defer addrMu.Unlock(); return addr })
	if err != nil {
		t.Fatal(err)
	}
	defer ca.Close()
	startOpts(t, home, "boot-1", time.Second, 30*time.Second, false, func(c *config.Config) {
		c.Listen = "127.0.0.1:0"
		c.TLS = config.TLSConfig{ACME: &config.ACMEConfig{Domains: []string{"panel.example.test"}, Email: "owner@example.test", DirectoryURL: ca.URL}}
	}, func(o *Options) {
		o.DisableHTTP = false
		o.ACME = func(a *tlscert.ACMEOptions) { a.RetryMin, a.RetryMax = 100*time.Millisecond, 200*time.Millisecond }
	})
	base := listenAddr(t, home)
	addrMu.Lock()
	addr = strings.TrimPrefix(base, "https://")
	addrMu.Unlock()
	hc := httpsClient(ca.Roots(), "panel.example.test")
	deadline := time.Now().Add(20 * time.Second)
	for {
		res, err := hc.Get(base + "/api/v1/healthz")
		if err == nil {
			res.Body.Close()
			if res.StatusCode != 200 || res.Header.Get("Strict-Transport-Security") == "" {
				t.Fatalf("healthz %d %v", res.StatusCode, res.Header)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no certificate from the CA: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if v := ca.Validated(); len(v) != 1 || v[0] != "panel.example.test" {
		t.Fatalf("validated %v", v)
	}
	dir := filepath.Join(home, "acme")
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("acme dir: %v %v", fi, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 3 {
		t.Fatalf("acme dir: %v", entries)
	}
	for _, e := range entries {
		fi, _ := e.Info()
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v", e.Name(), fi.Mode())
		}
	}
}

func TestBadCertificateRefusesStart(t *testing.T) {
	home := t.TempDir()
	cfg := config.Default(home)
	cfg.TLS = config.TLSConfig{CertFile: filepath.Join(home, "missing.crt"), KeyFile: filepath.Join(home, "missing.key")}
	if _, err := New(context.Background(), cfg, Options{DisableHTTP: true}); err == nil || !strings.Contains(err.Error(), "missing.crt") {
		t.Fatalf("started without its certificate: %v", err)
	}
}

// TestHandshakeErrorsSummarized: failed TLS handshakes on a public port
// do not fill the log.
func TestHandshakeErrorsSummarized(t *testing.T) {
	var logs lockedBuf
	now := time.Unix(1_800_000_000, 0)
	l := &serverErrorLog{log: slog.New(slog.NewTextHandler(&logs, nil)), now: func() time.Time { return now }}
	for i := 0; i < 500; i++ {
		fmt.Fprintf(l, "http: TLS handshake error from 203.0.113.%d:5555: EOF\n", i%250)
	}
	now = now.Add(61 * time.Second)
	fmt.Fprintf(l, "http: TLS handshake error from 203.0.113.9:5555: EOF\n")
	fmt.Fprintf(l, "http: Accept error: too many open files\n")
	out := logs.String()
	if n := strings.Count(out, "tls handshakes failed"); n != 2 || !strings.Contains(out, "count=500") ||
		!strings.Contains(out, "too many open files") {
		t.Fatalf("log:\n%s", out)
	}
}
