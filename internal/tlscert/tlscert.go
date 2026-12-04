// Package tlscert supplies the certificate of the panel's own HTTPS
// (SPEC-0013 C1): from PEM files that are read again when they change
// (Files), or obtained and renewed from an ACME CA such as Let's Encrypt
// with the TLS-ALPN-01 challenge (ACME).
package tlscert

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/acme"
)

// Source hands out the certificate for TLS handshakes. Implementations
// must be safe for concurrent use: GetCertificate runs on every
// handshake.
type Source interface {
	GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error)
}

// ServerConfig is the TLS configuration of the panel's listener for src:
// TLS 1.2 and later, HTTP/1.1 only (the limits on requests without
// credentials of SPEC-0013 A2 count connections), plus the ACME
// challenge protocol when src is an *ACME.
func ServerConfig(src Source) *tls.Config {
	protos := []string{"http/1.1"}
	if _, ok := src.(*ACME); ok {
		protos = append(protos, acme.ALPNProto)
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: src.GetCertificate, NextProtos: protos}
}

// leafOf returns the parsed leaf of c (parsing it when tls did not).
func leafOf(c *tls.Certificate) (*x509.Certificate, error) {
	if c.Leaf != nil {
		return c.Leaf, nil
	}
	if len(c.Certificate) == 0 {
		return nil, fmt.Errorf("no certificate")
	}
	leaf, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("parse certificate: %w", err)
	}
	c.Leaf = leaf
	return leaf, nil
}

// describe is what the logs say about a certificate: its names and when
// it expires (never key material).
func describe(leaf *x509.Certificate) []any {
	names := slices.Clone(leaf.DNSNames)
	for _, ip := range leaf.IPAddresses {
		names = append(names, ip.String())
	}
	if len(names) == 0 && leaf.Subject.CommonName != "" {
		names = []string{leaf.Subject.CommonName}
	}
	return []any{"names", strings.Join(names, ","), "not_after", leaf.NotAfter.UTC().Format(time.RFC3339)}
}
