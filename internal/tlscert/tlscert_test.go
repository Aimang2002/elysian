package tlscert_test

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

	"github.com/Aimang2002/elysian/internal/tlscert"
	"github.com/Aimang2002/elysian/internal/tlscert/acmetest"
)

// syncBuf is a log sink safe for concurrent writes.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// selfSigned writes a self-signed certificate for name to dir/<base>.crt
// and .key and returns its serial number.
func selfSigned(t *testing.T, dir, base, name string, serial int64) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kd, _ := x509.MarshalPKCS8PrivateKey(key)
	cf, kf := filepath.Join(dir, base+".crt"), filepath.Join(dir, base+".key")
	writeAtomic(t, cf, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
	writeAtomic(t, kf, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd}), 0o600)
	return cf, kf
}

func writeAtomic(t *testing.T, path string, b []byte, mode os.FileMode) {
	t.Helper()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

// serve runs an HTTPS server with src on 127.0.0.1 and returns its
// address.
func serve(t *testing.T, src tlscert.Source) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") }),
		ReadHeaderTimeout: 5 * time.Second, ErrorLog: nil}
	srv.SetKeepAlivesEnabled(false)
	go func() { _ = srv.Serve(tls.NewListener(ln, tlscert.ServerConfig(src))) }()
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().String()
}

// served returns the serial of the certificate the server presents for
// name, verified against roots when given.
func served(t *testing.T, addr, name string, roots *x509.CertPool) (*big.Int, error) {
	t.Helper()
	cfg := &tls.Config{ServerName: name, RootCAs: roots, InsecureSkipVerify: roots == nil} // #nosec G402 -- test certificates
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", addr, cfg)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	return conn.ConnectionState().PeerCertificates[0].SerialNumber, nil
}

// TestFilesReload is SPEC-0013 C1: certificate files are served and a
// replaced certificate is used without a restart; files that cannot be
// loaded keep the previous one.
func TestFilesReload(t *testing.T) {
	dir := t.TempDir()
	cf, kf := selfSigned(t, dir, "panel", "panel.test", 1)
	var logs syncBuf
	log := slog.New(slog.NewTextHandler(&logs, nil))
	f, err := tlscert.LoadFiles(cf, kf, log)
	if err != nil {
		t.Fatal(err)
	}
	addr := serve(t, f)
	if s, err := served(t, addr, "panel.test", nil); err != nil || s.Int64() != 1 {
		t.Fatalf("serial %v, %v", s, err)
	}
	// Renewal: new files moved into place (as certbot and most tools do).
	selfSigned(t, dir, "panel", "panel.test", 2)
	deadline := time.Now().Add(5 * time.Second)
	for {
		s, err := served(t, addr, "panel.test", nil)
		if err == nil && s.Int64() == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("replaced certificate not served: %v %v", s, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(logs.String(), "tls certificate reloaded") {
		t.Fatalf("no reload log: %s", logs.String())
	}
	// A broken certificate file: the previous certificate stays, once
	// logged.
	writeAtomic(t, cf, []byte("not a certificate"), 0o644)
	time.Sleep(tlscert.CheckInterval + 200*time.Millisecond)
	for i := 0; i < 3; i++ {
		if s, err := served(t, addr, "panel.test", nil); err != nil || s.Int64() != 2 {
			t.Fatalf("after a broken file: %v %v", s, err)
		}
	}
	if n := strings.Count(logs.String(), "cannot be loaded"); n != 1 {
		t.Fatalf("%d warnings about the broken file: %s", n, logs.String())
	}
	// Fixed again: picked up.
	selfSigned(t, dir, "panel", "panel.test", 3)
	deadline = time.Now().Add(5 * time.Second)
	for {
		if s, _ := served(t, addr, "panel.test", nil); s != nil && s.Int64() == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fixed certificate not served")
		}
		time.Sleep(100 * time.Millisecond)
	}
	// HTTP/1.1 only, TLS 1.2 at least.
	conn, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"h2", "http/1.1"}, MaxVersion: tls.VersionTLS13}) // #nosec G402 -- test
	if err != nil {
		t.Fatal(err)
	}
	if p := conn.ConnectionState().NegotiatedProtocol; p != "http/1.1" {
		t.Fatalf("negotiated %q", p)
	}
	conn.Close()
	if _, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true, MaxVersion: tls.VersionTLS11}); err == nil { // #nosec G402 -- test
		t.Fatal("TLS 1.1 accepted")
	}
}

func TestLoadFilesRefusesBadFiles(t *testing.T) {
	dir := t.TempDir()
	cf, kf := selfSigned(t, dir, "a", "a.test", 1)
	_, kf2 := selfSigned(t, dir, "b", "b.test", 2)
	if _, err := tlscert.LoadFiles(cf, kf2, nil); err == nil {
		t.Fatal("mismatched key accepted")
	}
	if _, err := tlscert.LoadFiles(filepath.Join(dir, "missing.crt"), kf, nil); err == nil {
		t.Fatal("missing certificate accepted")
	}
	// A key other users can read: loaded, with a warning.
	if err := os.Chmod(kf, 0o644); err != nil {
		t.Fatal(err)
	}
	var logs syncBuf
	if _, err := tlscert.LoadFiles(cf, kf, slog.New(slog.NewTextHandler(&logs, nil))); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "readable by other users") {
		t.Fatalf("no warning: %s", logs.String())
	}
}

// TestACMEObtainRenewCache is SPEC-0013 C1 with a fake CA: the
// certificate is obtained through TLS-ALPN-01 answered by the panel's own
// listener, cached 0600, renewed before it expires, reused after a
// restart; a failing validation is retried and serves nothing in the
// meantime.
func TestACMEObtainRenewCache(t *testing.T) {
	var addr string
	var addrMu sync.Mutex
	ca, err := acmetest.New(func(string) string { addrMu.Lock(); defer addrMu.Unlock(); return addr })
	if err != nil {
		t.Fatal(err)
	}
	defer ca.Close()
	cache := filepath.Join(t.TempDir(), "acme")
	var logs syncBuf
	opts := tlscert.ACMEOptions{Domains: []string{"panel.example.test", "www.panel.example.test"}, Email: "owner@example.test",
		DirectoryURL: ca.URL, CacheDir: cache, Log: slog.New(slog.NewTextHandler(&logs, nil)),
		RetryMin: 100 * time.Millisecond, RetryMax: 200 * time.Millisecond}
	m, err := tlscert.NewACME(opts)
	if err != nil {
		t.Fatal(err)
	}
	a := serve(t, m)
	addrMu.Lock()
	addr = a
	addrMu.Unlock()

	// Nothing obtained yet: handshakes fail.
	if _, err := served(t, a, "panel.example.test", nil); err == nil {
		t.Fatal("handshake before a certificate")
	}
	ca.SetRefuse(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	waitFor(t, func() bool { return strings.Count(logs.String(), "cannot obtain") >= 2 }, "retries after failed validations")
	if m.Current() != nil {
		t.Fatal("certificate without validation")
	}
	ca.SetValidity(3 * time.Second) // due for renewal after 2s
	ca.SetRefuse(false)
	waitFor(t, func() bool { return m.Current() != nil }, "first certificate")
	first, err := served(t, a, "www.panel.example.test", ca.Roots())
	if err != nil {
		t.Fatal(err)
	}
	if v := ca.Validated(); len(v) < 2 {
		t.Fatalf("validated %v", v)
	}
	for _, f := range []string{"account.key", "cert.pem", "key.pem"} {
		fi, err := os.Stat(filepath.Join(cache, f))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", f, fi, err)
		}
	}
	if fi, _ := os.Stat(cache); fi.Mode().Perm() != 0o700 {
		t.Fatalf("cache dir %v", fi.Mode())
	}
	// Renewal before expiry.
	ca.SetValidity(time.Hour)
	waitFor(t, func() bool {
		s, err := served(t, a, "panel.example.test", ca.Roots())
		return err == nil && s.Cmp(first) != 0
	}, "renewed certificate")
	cancel()
	<-done
	issued := ca.Issued()
	if issued < 2 {
		t.Fatalf("issued %d", issued)
	}
	// Restart: the cached certificate is used without asking the CA.
	m2, err := tlscert.NewACME(opts)
	if err != nil {
		t.Fatal(err)
	}
	if m2.Current() == nil {
		t.Fatal("cached certificate not loaded")
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan struct{})
	go func() { m2.Run(ctx2); close(done2) }()
	time.Sleep(300 * time.Millisecond)
	cancel2()
	<-done2
	if ca.Issued() != issued {
		t.Fatalf("restart asked the CA again: %d -> %d", issued, ca.Issued())
	}
	// Other domains: the cache does not cover them.
	o3 := opts
	o3.Domains = []string{"other.example.test"}
	m3, err := tlscert.NewACME(o3)
	if err != nil || m3.Current() != nil {
		t.Fatalf("cache used for other domains: %v", err)
	}
	if strings.Contains(logs.String(), "PRIVATE KEY") {
		t.Fatal("key material in the log")
	}
}

func waitFor(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
