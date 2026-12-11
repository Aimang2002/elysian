package tlscert

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/acme"

	"github.com/Aimang2002/elysian/internal/fsutil"
)

// ACMEOptions configure an ACME certificate.
type ACMEOptions struct {
	// Domains the certificate covers; Email the account's contact
	// (optional); DirectoryURL the CA (default Let's Encrypt).
	Domains      []string
	Email        string
	DirectoryURL string
	// CacheDir keeps the account key and the certificate (created 0700,
	// files 0600).
	CacheDir string
	Log      *slog.Logger
	// HTTPClient talks to the CA (nil: http.DefaultClient).
	HTTPClient *http.Client
	// RenewBefore: renew when less than this is left, at most a third of
	// the certificate's lifetime (default 30 days).
	RenewBefore time.Duration
	// RetryMin and RetryMax bound the pause after a failed attempt, which
	// doubles each time (default 5m and 1h: Let's Encrypt allows five
	// failed validations per name an hour).
	RetryMin, RetryMax time.Duration
	// Timeout bounds one attempt (default 10m).
	Timeout time.Duration
	// Now is the clock (default time.Now).
	Now func() time.Time
}

// Files in the ACME cache directory.
const (
	acmeAccountKey = "account.key"
	acmeCertFile   = "cert.pem"
	acmeKeyFile    = "key.pem"
)

// ACME obtains a certificate for the configured domains from an ACME CA
// with the TLS-ALPN-01 challenge, which the panel's own listener answers
// (the CA connects to port 443 of each domain), and renews it before it
// expires. The certificate and the account key are kept in the cache
// directory, so a restart reuses them. Until the first certificate is
// obtained, handshakes other than the CA's fail.
type ACME struct {
	opt  ACMEOptions
	cert atomic.Pointer[tls.Certificate]

	mu         sync.Mutex
	challenges map[string]*tls.Certificate

	// client belongs to Run.
	client *acme.Client
}

// NewACME prepares the cache directory and loads a cached certificate
// that still covers the domains. It contacts nobody; Run does.
func NewACME(o ACMEOptions) (*ACME, error) {
	if len(o.Domains) == 0 {
		return nil, errors.New("acme: no domains")
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.DirectoryURL == "" {
		o.DirectoryURL = acme.LetsEncryptURL
	}
	if o.RenewBefore <= 0 {
		o.RenewBefore = 30 * 24 * time.Hour
	}
	if o.RetryMin <= 0 {
		o.RetryMin = 5 * time.Minute
	}
	if o.RetryMax < o.RetryMin {
		o.RetryMax = max(time.Hour, o.RetryMin)
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Minute
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	o.Domains = slices.Clone(o.Domains)
	for i, d := range o.Domains {
		o.Domains[i] = strings.ToLower(d)
	}
	if err := os.MkdirAll(o.CacheDir, 0o700); err != nil {
		return nil, fmt.Errorf("acme cache: %w", err)
	}
	if err := os.Chmod(o.CacheDir, 0o700); err != nil {
		return nil, fmt.Errorf("acme cache: %w", err)
	}
	m := &ACME{opt: o, challenges: map[string]*tls.Certificate{}}
	switch c, err := m.loadCached(); {
	case err == nil:
		m.cert.Store(c)
		o.Log.Info("tls certificate loaded from the acme cache", describe(c.Leaf)...)
	case !errors.Is(err, os.ErrNotExist):
		o.Log.Warn("acme: the cached certificate is not usable; a new one will be requested", "err", err)
	}
	return m, nil
}

// Domains returns the domains the certificate covers.
func (m *ACME) Domains() []string { return slices.Clone(m.opt.Domains) }

// Current returns the certificate in use (nil before the first one).
func (m *ACME) Current() *tls.Certificate { return m.cert.Load() }

// GetCertificate answers the CA's TLS-ALPN-01 validation with the
// challenge certificate and everyone else with the obtained certificate.
func (m *ACME) GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	if slices.Contains(hello.SupportedProtos, acme.ALPNProto) {
		m.mu.Lock()
		c := m.challenges[strings.ToLower(strings.TrimSuffix(hello.ServerName, "."))]
		m.mu.Unlock()
		if c == nil {
			return nil, fmt.Errorf("acme: no challenge pending for %q", hello.ServerName)
		}
		return c, nil
	}
	if c := m.cert.Load(); c != nil {
		return c, nil
	}
	return nil, errors.New("acme: the tls certificate has not been obtained yet")
}

// Run obtains the certificate when there is none or it is due for
// renewal, and sleeps until the next renewal, until ctx is done. A failed
// attempt is logged and retried after a pause that doubles up to
// RetryMax.
func (m *ACME) Run(ctx context.Context) {
	retry := m.opt.RetryMin
	for {
		wait := m.untilRenewal()
		if wait <= 0 {
			if err := m.obtain(ctx); err != nil {
				if ctx.Err() != nil {
					return
				}
				m.opt.Log.Warn("acme: cannot obtain the tls certificate; trying again later", "err", err,
					"domains", strings.Join(m.opt.Domains, ","), "retry_in", retry.String())
				wait = retry
				retry = min(retry*2, m.opt.RetryMax)
			} else {
				retry = m.opt.RetryMin
				// A certificate that is due at once (a CA issuing very
				// short ones) is not asked for again in a tight loop.
				wait = max(m.untilRenewal(), m.opt.RetryMin)
			}
		}
		// Look again at least twice a day (suspend, clock changes).
		t := time.NewTimer(min(wait, 12*time.Hour))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// untilRenewal is the time left before the certificate is due (0 when
// there is none).
func (m *ACME) untilRenewal() time.Duration {
	c := m.cert.Load()
	if c == nil {
		return 0
	}
	leaf := c.Leaf
	before := min(m.opt.RenewBefore, leaf.NotAfter.Sub(leaf.NotBefore)/3)
	return leaf.NotAfter.Add(-before).Sub(m.opt.Now())
}

// usable checks that a certificate covers every domain and has not
// expired.
func (m *ACME) usable(c *tls.Certificate) error {
	leaf, err := leafOf(c)
	if err != nil {
		return err
	}
	for _, d := range m.opt.Domains {
		if err := leaf.VerifyHostname(d); err != nil {
			return fmt.Errorf("the certificate does not cover %s", d)
		}
	}
	if !m.opt.Now().Before(leaf.NotAfter) {
		return fmt.Errorf("the certificate expired at %s", leaf.NotAfter.UTC().Format(time.RFC3339))
	}
	return nil
}

func (m *ACME) loadCached() (*tls.Certificate, error) {
	certPEM, err := os.ReadFile(filepath.Join(m.opt.CacheDir, acmeCertFile))
	if err != nil {
		return nil, err
	}
	keyPEM, err := os.ReadFile(filepath.Join(m.opt.CacheDir, acmeKeyFile))
	if err != nil {
		return nil, err
	}
	c, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	if err := m.usable(&c); err != nil {
		return nil, err
	}
	return &c, nil
}

func (m *ACME) setChallenge(domain string, c *tls.Certificate) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c == nil {
		delete(m.challenges, domain)
		return
	}
	m.challenges[domain] = c
}

// account returns the ACME client with the cached account key (created
// the first time) and makes sure the account exists. Enabling tls.acme
// agrees to the CA's terms of service.
func (m *ACME) account(ctx context.Context) (*acme.Client, error) {
	if m.client != nil {
		return m.client, nil
	}
	key, err := m.accountKey()
	if err != nil {
		return nil, err
	}
	c := &acme.Client{Key: key, DirectoryURL: m.opt.DirectoryURL, HTTPClient: m.opt.HTTPClient, UserAgent: "elysian"}
	acct := &acme.Account{}
	if m.opt.Email != "" {
		acct.Contact = []string{"mailto:" + m.opt.Email}
	}
	if _, err := c.Register(ctx, acct, acme.AcceptTOS); err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return nil, fmt.Errorf("register the acme account: %w", err)
	}
	m.client = c
	return c, nil
}

func (m *ACME) accountKey() (crypto.Signer, error) {
	path := filepath.Join(m.opt.CacheDir, acmeAccountKey)
	if b, err := os.ReadFile(path); err == nil {
		return parseKey(b)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("acme account key: %w", err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	b, err := marshalKey(key)
	if err != nil {
		return nil, err
	}
	if err := fsutil.AtomicWrite(path, b, 0o600); err != nil {
		return nil, fmt.Errorf("acme account key: %w", err)
	}
	return key, nil
}

func parseKey(b []byte) (crypto.Signer, error) {
	blk, _ := pem.Decode(b)
	if blk == nil {
		return nil, errors.New("acme: no PEM key")
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("acme: parse key: %w", err)
	}
	s, ok := k.(crypto.Signer)
	if !ok {
		return nil, errors.New("acme: key cannot sign")
	}
	return s, nil
}

func marshalKey(k crypto.Signer) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// obtain runs one order: authorize every domain with TLS-ALPN-01,
// finalize with a new key, store the certificate and use it.
func (m *ACME) obtain(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, m.opt.Timeout)
	defer cancel()
	client, err := m.account(ctx)
	if err != nil {
		return err
	}
	order, err := client.AuthorizeOrder(ctx, acme.DomainIDs(m.opt.Domains...))
	if err != nil {
		return fmt.Errorf("new order: %w", err)
	}
	for _, u := range order.AuthzURLs {
		if err := m.authorize(ctx, client, u); err != nil {
			return err
		}
	}
	if order, err = client.WaitOrder(ctx, order.URI); err != nil {
		return fmt.Errorf("order: %w", err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader,
		&x509.CertificateRequest{Subject: pkix.Name{CommonName: m.opt.Domains[0]}, DNSNames: m.opt.Domains}, key)
	if err != nil {
		return err
	}
	der, _, err := client.CreateOrderCert(ctx, order.FinalizeURL, csr, true)
	if err != nil {
		return fmt.Errorf("finalize: %w", err)
	}
	c := &tls.Certificate{Certificate: der, PrivateKey: key}
	if err := m.usable(c); err != nil {
		return fmt.Errorf("the CA returned an unusable certificate: %w", err)
	}
	var chain []byte
	for _, b := range der {
		chain = append(chain, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: b})...)
	}
	keyPEM, err := marshalKey(key)
	if err != nil {
		return err
	}
	// Key first: a cache with a new certificate and an old key is not
	// loadable, one with an old certificate and a new key neither; both
	// are simply obtained again.
	if err := fsutil.AtomicWrite(filepath.Join(m.opt.CacheDir, acmeKeyFile), keyPEM, 0o600); err != nil {
		m.opt.Log.Warn("acme: cannot cache the certificate", "err", err)
	} else if err := fsutil.AtomicWrite(filepath.Join(m.opt.CacheDir, acmeCertFile), chain, 0o600); err != nil {
		m.opt.Log.Warn("acme: cannot cache the certificate", "err", err)
	}
	m.cert.Store(c)
	m.opt.Log.Info("acme: tls certificate obtained", describe(c.Leaf)...)
	return nil
}

func (m *ACME) authorize(ctx context.Context, client *acme.Client, url string) error {
	z, err := client.GetAuthorization(ctx, url)
	if err != nil {
		return fmt.Errorf("authorization: %w", err)
	}
	if z.Status == acme.StatusValid {
		return nil
	}
	name := strings.ToLower(z.Identifier.Value)
	if z.Status != acme.StatusPending {
		return fmt.Errorf("authorization for %s is %s", name, z.Status)
	}
	var chal *acme.Challenge
	for _, c := range z.Challenges {
		if c.Type == "tls-alpn-01" {
			chal = c
		}
	}
	if chal == nil {
		return fmt.Errorf("the CA offers no tls-alpn-01 challenge for %s", name)
	}
	cert, err := client.TLSALPN01ChallengeCert(chal.Token, name)
	if err != nil {
		return err
	}
	m.setChallenge(name, &cert)
	defer m.setChallenge(name, nil)
	if _, err := client.Accept(ctx, chal); err != nil {
		return fmt.Errorf("accept the challenge for %s: %w", name, err)
	}
	if _, err := client.WaitAuthorization(ctx, z.URI); err != nil {
		return fmt.Errorf("validation of %s (the CA connects to port 443 of it): %w", name, err)
	}
	return nil
}
