package auth

import (
	"crypto/rand"
	"fmt"
	"hash/crc32"
	"math/big"
	"strings"
)

// PATPrefix starts every API token secret since M3 (ADR-0014 section 4):
// ops_pat_, 30 random base62 characters and a 6-character base62 CRC32
// checksum of them. The prefix makes leaked secrets easy to scan for; the
// checksum rejects typos and truncation without a database lookup.
const PATPrefix = "ops_pat_"

const (
	base62     = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	patRandLen = 30
	patSumLen  = 6
)

func encode62(n uint64, width int) string {
	b := make([]byte, width)
	for i := width - 1; i >= 0; i-- {
		b[i] = base62[n%62]
		n /= 62
	}
	return string(b)
}

// Agent credential prefixes (SPEC-0007 3.3): the long-lived credential and
// the session, with the same format as ops_pat_.
const (
	AgentPrefix   = "ops_agt_"
	SessionPrefix = "ops_ses_"
)

// NewPAT returns a new token secret.
func NewPAT() (string, error) { return newSecret(PATPrefix) }

// ValidPAT checks a secret's format and checksum.
func ValidPAT(secret string) bool { return validSecret(PATPrefix, secret) }

// newSecret returns a new secret with the given prefix.
func newSecret(prefix string) (string, error) {
	var sb strings.Builder
	max := big.NewInt(62)
	for i := 0; i < patRandLen; i++ {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", fmt.Errorf("generate token: %w", err)
		}
		sb.WriteByte(base62[n.Int64()])
	}
	r := sb.String()
	return prefix + r + encode62(uint64(crc32.ChecksumIEEE([]byte(r))), patSumLen), nil
}

// validSecret checks a prefixed secret's format and checksum.
func validSecret(prefix, secret string) bool {
	body, ok := strings.CutPrefix(secret, prefix)
	if !ok || len(body) != patRandLen+patSumLen {
		return false
	}
	for i := 0; i < len(body); i++ {
		if !strings.ContainsRune(base62, rune(body[i])) {
			return false
		}
	}
	r, sum := body[:patRandLen], body[patRandLen:]
	return encode62(uint64(crc32.ChecksumIEEE([]byte(r))), patSumLen) == sum
}
