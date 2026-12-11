package notify

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/notify/smtptest"
)

func testCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

func TestEmailDelivery(t *testing.T) {
	cert, pool := testCert(t)
	const password = "smtp-auth-code-SECRET"
	sec := mapSecrets{"smtp_password": password}
	msg := core.Message{Title: "🔴 critical · 服务器失联", Body: "连续 3 次检查失败\n第二行", Severity: core.SeverityCritical,
		Time: time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)}

	for _, mode := range []string{SecurityTLS, SecurityStartTLS, SecurityNone} {
		t.Run(mode, func(t *testing.T) {
			srv := smtptest.Start(t, smtptest.Options{Mode: mode, Cert: cert, Password: password})
			ch := core.ChannelConfig{Name: "mail", Type: KindEmail, SecretRef: "smtp_password"}
			cfg := SMTPConfig{Host: "127.0.0.1", Port: srv.Port, Security: mode, Username: "elysian@example.com",
				To: []string{"owner@example.com"}, TLS: &tls.Config{RootCAs: pool}}
			n, err := NewEmail(ch, cfg, sec)
			if err != nil {
				t.Fatal(err)
			}
			if err := n.Send(context.Background(), msg); err != nil {
				t.Fatalf("send: %v", err)
			}
			m := srv.Messages()
			if len(m) != 1 {
				t.Fatalf("got %d messages", len(m))
			}
			got := m[0]
			if got.From != "elysian@example.com" || strings.Join(got.To, ",") != "owner@example.com" || got.User != "elysian@example.com" {
				t.Fatalf("envelope %+v", got)
			}
			if got.TLS != (mode != SecurityNone) {
				t.Fatalf("tls=%v in mode %s", got.TLS, mode)
			}
			if got.Subject != msg.Title || got.Body != strings.ReplaceAll(msg.Body, "\n", "\r\n") {
				t.Fatalf("subject %q body %q", got.Subject, got.Body)
			}
		})
	}
}

func TestEmailWrongPasswordIsRedacted(t *testing.T) {
	cert, pool := testCert(t)
	srv := smtptest.Start(t, smtptest.Options{Mode: SecurityTLS, Cert: cert, Password: "right", EchoAuth: true})
	ch := core.ChannelConfig{Name: "mail", Type: KindEmail, SecretRef: "p"}
	n, err := NewEmail(ch, SMTPConfig{Host: "127.0.0.1", Port: srv.Port, From: "elysian@example.com",
		To: []string{"owner@example.com"}, TLS: &tls.Config{RootCAs: pool}}, mapSecrets{"p": "WRONG-SECRET-123"})
	if err != nil {
		t.Fatal(err)
	}
	err = n.Send(context.Background(), core.Message{Title: "x"})
	if err == nil || strings.Contains(err.Error(), "WRONG-SECRET-123") {
		t.Fatalf("want a redacted login error, got %v", err)
	}
}

func TestEmailRefusesUntrustedCertificate(t *testing.T) {
	cert, _ := testCert(t)
	srv := smtptest.Start(t, smtptest.Options{Mode: SecurityTLS, Cert: cert, Password: "p"})
	n, err := NewEmail(core.ChannelConfig{Name: "mail", SecretRef: "p"},
		SMTPConfig{Host: "127.0.0.1", Port: srv.Port, From: "elysian@example.com", To: []string{"o@example.com"}}, mapSecrets{"p": "p"})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Send(context.Background(), core.Message{Title: "x"}); err == nil {
		t.Fatal("a self-signed certificate must not be accepted")
	}
	if len(srv.Messages()) != 0 {
		t.Fatal("nothing may be delivered")
	}
}

func TestValidateEmail(t *testing.T) {
	ch := core.ChannelConfig{Name: "mail", SecretRef: "p"}
	ok := SMTPConfig{Host: "smtp.example.com", Username: "elysian@example.com", To: []string{"o@example.com"}}
	if err := ValidateEmail(ch, ok); err != nil {
		t.Fatalf("valid config refused: %v", err)
	}
	cases := map[string]func(c *SMTPConfig, ch *core.ChannelConfig){
		"no host":           func(c *SMTPConfig, _ *core.ChannelConfig) { c.Host = "" },
		"no recipient":      func(c *SMTPConfig, _ *core.ChannelConfig) { c.To = nil },
		"bad recipient":     func(c *SMTPConfig, _ *core.ChannelConfig) { c.To = []string{"nope"} },
		"no sender":         func(c *SMTPConfig, _ *core.ChannelConfig) { c.Username = "" },
		"bad security":      func(c *SMTPConfig, _ *core.ChannelConfig) { c.Security = "ssl" },
		"plain to a remote": func(c *SMTPConfig, _ *core.ChannelConfig) { c.Security = SecurityNone },
		"no password":       func(_ *SMTPConfig, ch *core.ChannelConfig) { ch.SecretRef = "" },
		"port out of range": func(c *SMTPConfig, _ *core.ChannelConfig) { c.Port = 70000 },
	}
	for name, mutate := range cases {
		c, cc := ok, ch
		c.To = append([]string(nil), ok.To...)
		mutate(&c, &cc)
		if err := ValidateEmail(cc, c); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	local := SMTPConfig{Host: "127.0.0.1", Security: SecurityNone, From: "elysian@example.com", To: []string{"o@example.com"}}
	if err := ValidateEmail(core.ChannelConfig{Name: "mail"}, local); err != nil {
		t.Fatalf("plain loopback (development) refused: %v", err)
	}
}
