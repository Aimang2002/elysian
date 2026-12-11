// Package acmetest is a minimal ACME CA (RFC 8555) for tests: it issues
// certificates from its own test root after validating the TLS-ALPN-01
// challenge by connecting to an address the test names (instead of port
// 443 of the domain). It never talks to a real CA. JWS signatures are not
// verified; nonces are handed out but not checked.
package acmetest

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// idPeACMEIdentifier is the TLS-ALPN-01 certificate extension (RFC 8737).
var idPeACMEIdentifier = asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 1, 31}

// CA is the fake CA. Its directory is at URL (plain HTTP on 127.0.0.1).
type CA struct {
	URL string

	srv     *httptest.Server
	target  func(domain string) string
	root    *x509.Certificate
	rootKey *ecdsa.PrivateKey

	mu        sync.Mutex
	validity  time.Duration
	refuse    bool
	next      int
	accounts  map[string]string // account URL -> key thumbprint
	thumbs    map[string]string // thumbprint -> account URL
	orders    map[string]*order
	authzs    map[string]*authz
	chals     map[string]*authz
	certs     map[string][]byte
	issued    int
	validated []string
}

type order struct {
	id, status, account string
	domains             []string
	authzs              []string
	cert                string
	problem             string
}

type authz struct {
	id, status, domain, token, order string
}

// New starts a CA that validates a domain by connecting to target(domain)
// (host:port). Close stops it.
func New(target func(domain string) string) (*CA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "elysian acmetest root"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), IsCA: true,
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	root, _ := x509.ParseCertificate(der)
	ca := &CA{target: target, root: root, rootKey: key, validity: 90 * 24 * time.Hour,
		accounts: map[string]string{}, thumbs: map[string]string{}, orders: map[string]*order{}, authzs: map[string]*authz{},
		chals: map[string]*authz{}, certs: map[string][]byte{}}
	ca.srv = httptest.NewServer(http.HandlerFunc(ca.serve))
	ca.URL = ca.srv.URL + "/dir"
	return ca, nil
}

// Close stops the CA.
func (ca *CA) Close() { ca.srv.Close() }

// Roots is a pool with the CA's root, to verify issued certificates.
func (ca *CA) Roots() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(ca.root)
	return p
}

// SetValidity sets the lifetime of the certificates issued from now on.
func (ca *CA) SetValidity(d time.Duration) {
	ca.mu.Lock()
	defer ca.mu.Unlock()
	ca.validity = d
}

// SetRefuse makes every challenge validation fail (true) or work again.
func (ca *CA) SetRefuse(v bool) {
	ca.mu.Lock()
	defer ca.mu.Unlock()
	ca.refuse = v
}

// Issued is the number of certificates issued so far.
func (ca *CA) Issued() int {
	ca.mu.Lock()
	defer ca.mu.Unlock()
	return ca.issued
}

// Validated lists the domains whose challenge was validated, in order.
func (ca *CA) Validated() []string {
	ca.mu.Lock()
	defer ca.mu.Unlock()
	return slices.Clone(ca.validated)
}

func (ca *CA) id(prefix string) string {
	ca.next++
	return prefix + strconv.Itoa(ca.next)
}

func (ca *CA) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Replay-Nonce", base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(time.Now().UnixNano(), 10))))
	if r.URL.Path == "/dir" {
		base := ca.srv.URL
		writeJSON(w, 200, map[string]any{"newNonce": base + "/nonce", "newAccount": base + "/new-account",
			"newOrder": base + "/new-order", "revokeCert": base + "/revoke", "keyChange": base + "/key-change",
			"meta": map[string]any{"termsOfService": base + "/terms"}})
		return
	}
	if r.URL.Path == "/nonce" {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		problem(w, 405, "malformed", "POST only")
		return
	}
	hdr, payload, err := parseJWS(r)
	if err != nil {
		problem(w, 400, "malformed", err.Error())
		return
	}
	ca.mu.Lock()
	defer ca.mu.Unlock()
	if r.URL.Path == "/new-account" {
		thumb, err := thumbprint(hdr.JWK)
		if err != nil {
			problem(w, 400, "malformed", err.Error())
			return
		}
		if u, ok := ca.thumbs[thumb]; ok {
			w.Header().Set("Location", u)
			writeJSON(w, 200, map[string]any{"status": "valid"})
			return
		}
		u := ca.srv.URL + "/acct/" + ca.id("a")
		ca.thumbs[thumb], ca.accounts[u] = u, thumb
		w.Header().Set("Location", u)
		writeJSON(w, 201, map[string]any{"status": "valid"})
		return
	}
	if _, ok := ca.accounts[hdr.KID]; !ok {
		problem(w, 400, "accountDoesNotExist", "unknown account")
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	switch {
	case parts[0] == "new-order":
		var req struct {
			Identifiers []struct{ Type, Value string }
		}
		if err := json.Unmarshal(payload, &req); err != nil || len(req.Identifiers) == 0 {
			problem(w, 400, "malformed", "identifiers")
			return
		}
		o := &order{id: ca.id("o"), status: "pending", account: hdr.KID}
		for _, id := range req.Identifiers {
			z := &authz{id: ca.id("z"), status: "pending", domain: id.Value, token: ca.id("token-"), order: o.id}
			ca.authzs[z.id], ca.chals[z.id] = z, z
			o.domains = append(o.domains, id.Value)
			o.authzs = append(o.authzs, z.id)
		}
		ca.orders[o.id] = o
		w.Header().Set("Location", ca.srv.URL+"/order/"+o.id)
		writeJSON(w, 201, ca.orderJSON(o))
	case parts[0] == "authz" && len(parts) == 2 && ca.authzs[parts[1]] != nil:
		writeJSON(w, 200, ca.authzJSON(ca.authzs[parts[1]]))
	case parts[0] == "chal" && len(parts) == 2 && ca.chals[parts[1]] != nil:
		z := ca.chals[parts[1]]
		if z.status == "pending" {
			ca.validate(z, ca.accounts[hdr.KID])
		}
		writeJSON(w, 200, ca.chalJSON(z))
	case parts[0] == "order" && len(parts) == 2 && ca.orders[parts[1]] != nil:
		writeJSON(w, 200, ca.orderJSON(ca.orders[parts[1]]))
	case parts[0] == "finalize" && len(parts) == 2 && ca.orders[parts[1]] != nil:
		o := ca.orders[parts[1]]
		if ca.orderStatus(o) != "ready" {
			problem(w, 403, "orderNotReady", "order is "+ca.orderStatus(o))
			return
		}
		if err := ca.issue(o, payload); err != nil {
			problem(w, 400, "badCSR", err.Error())
			return
		}
		w.Header().Set("Location", ca.srv.URL+"/order/"+o.id)
		writeJSON(w, 200, ca.orderJSON(o))
	case parts[0] == "cert" && len(parts) == 2 && ca.certs[parts[1]] != nil:
		w.Header().Set("Content-Type", "application/pem-certificate-chain")
		_, _ = w.Write(ca.certs[parts[1]])
	default:
		problem(w, 404, "malformed", "no such resource")
	}
}

// validate does the TLS-ALPN-01 check (RFC 8737) against target(domain).
// It runs with ca.mu held; the panel's answer does not call back here.
func (ca *CA) validate(z *authz, thumb string) {
	fail := func() { z.status = "invalid" }
	if ca.refuse {
		fail()
		return
	}
	d := &net.Dialer{Timeout: 5 * time.Second}
	conn, err := tls.DialWithDialer(d, "tcp", ca.target(z.domain), &tls.Config{ServerName: z.domain,
		NextProtos: []string{"acme-tls/1"}, InsecureSkipVerify: true}) // #nosec G402 -- the challenge certificate is self-signed by design
	if err != nil {
		fail()
		return
	}
	defer conn.Close()
	st := conn.ConnectionState()
	if st.NegotiatedProtocol != "acme-tls/1" || len(st.PeerCertificates) == 0 {
		fail()
		return
	}
	leaf := st.PeerCertificates[0]
	if !slices.Contains(leaf.DNSNames, z.domain) {
		fail()
		return
	}
	want := sha256.Sum256([]byte(z.token + "." + thumb))
	for _, ext := range leaf.Extensions {
		if !ext.Id.Equal(idPeACMEIdentifier) || !ext.Critical {
			continue
		}
		var got []byte
		if _, err := asn1.Unmarshal(ext.Value, &got); err == nil && bytes.Equal(got, want[:]) {
			z.status = "valid"
			ca.validated = append(ca.validated, z.domain)
			return
		}
	}
	fail()
}

func (ca *CA) issue(o *order, payload []byte) error {
	var req struct {
		CSR string `json:"csr"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return err
	}
	der, err := base64.RawURLEncoding.DecodeString(req.CSR)
	if err != nil {
		return err
	}
	csr, err := x509.ParseCertificateRequest(der)
	if err != nil {
		return err
	}
	if err := csr.CheckSignature(); err != nil {
		return err
	}
	a, b := slices.Clone(csr.DNSNames), slices.Clone(o.domains)
	slices.Sort(a)
	slices.Sort(b)
	if !slices.Equal(a, b) {
		return fmt.Errorf("CSR names %v, order %v", a, b)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	now := time.Now()
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: o.domains[0]}, DNSNames: o.domains,
		NotBefore: now, NotAfter: now.Add(ca.validity), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	cert, err := x509.CreateCertificate(rand.Reader, tmpl, ca.root, csr.PublicKey, ca.rootKey)
	if err != nil {
		return err
	}
	id := ca.id("c")
	ca.certs[id] = append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.root.Raw})...)
	o.cert = id
	ca.issued++
	return nil
}

func (ca *CA) orderStatus(o *order) string {
	if o.cert != "" {
		return "valid"
	}
	all := true
	for _, id := range o.authzs {
		switch ca.authzs[id].status {
		case "invalid":
			return "invalid"
		case "valid":
		default:
			all = false
		}
	}
	if all {
		return "ready"
	}
	return "pending"
}

func (ca *CA) orderJSON(o *order) map[string]any {
	ids := []map[string]string{}
	for _, d := range o.domains {
		ids = append(ids, map[string]string{"type": "dns", "value": d})
	}
	az := []string{}
	for _, id := range o.authzs {
		az = append(az, ca.srv.URL+"/authz/"+id)
	}
	out := map[string]any{"status": ca.orderStatus(o), "identifiers": ids, "authorizations": az,
		"finalize": ca.srv.URL + "/finalize/" + o.id}
	if o.cert != "" {
		out["certificate"] = ca.srv.URL + "/cert/" + o.cert
	}
	if out["status"] == "invalid" {
		out["error"] = map[string]any{"type": "urn:ietf:params:acme:error:unauthorized", "detail": "challenge failed"}
	}
	return out
}

func (ca *CA) chalJSON(z *authz) map[string]any {
	return map[string]any{"type": "tls-alpn-01", "url": ca.srv.URL + "/chal/" + z.id, "token": z.token, "status": z.status}
}

func (ca *CA) authzJSON(z *authz) map[string]any {
	return map[string]any{"status": z.status, "identifier": map[string]string{"type": "dns", "value": z.domain},
		"challenges": []any{ca.chalJSON(z)}}
}

type jwsHeader struct {
	KID string          `json:"kid"`
	JWK json.RawMessage `json:"jwk"`
}

func parseJWS(r *http.Request) (jwsHeader, []byte, error) {
	var env struct{ Protected, Payload string }
	var h jwsHeader
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&env); err != nil {
		return h, nil, fmt.Errorf("not a JWS: %v", err)
	}
	ph, err := base64.RawURLEncoding.DecodeString(env.Protected)
	if err != nil {
		return h, nil, err
	}
	if err := json.Unmarshal(ph, &h); err != nil {
		return h, nil, err
	}
	payload, err := base64.RawURLEncoding.DecodeString(env.Payload)
	return h, payload, err
}

// thumbprint is the RFC 7638 thumbprint of an EC or RSA JWK.
func thumbprint(raw json.RawMessage) (string, error) {
	var k struct{ Kty, Crv, X, Y, E, N string }
	if err := json.Unmarshal(raw, &k); err != nil {
		return "", err
	}
	var canon string
	switch k.Kty {
	case "EC":
		canon = fmt.Sprintf(`{"crv":%q,"kty":"EC","x":%q,"y":%q}`, k.Crv, k.X, k.Y)
	case "RSA":
		canon = fmt.Sprintf(`{"e":%q,"kty":"RSA","n":%q}`, k.E, k.N)
	default:
		return "", fmt.Errorf("unsupported key type %q", k.Kty)
	}
	sum := sha256.Sum256([]byte(canon))
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func problem(w http.ResponseWriter, status int, typ, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"type": "urn:ietf:params:acme:error:" + typ, "detail": detail})
}
