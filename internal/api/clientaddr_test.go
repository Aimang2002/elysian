package api

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

// TestClientAddress is SPEC-0013 C3: without trusted_proxies the source
// is the TCP peer, whatever the request claims; with them, only a listed
// proxy's X-Forwarded-For is believed, read from the right, up to the
// first hop that is not itself a trusted proxy.
func TestClientAddress(t *testing.T) {
	prefixes := func(ss ...string) []netip.Prefix {
		var out []netip.Prefix
		for _, s := range ss {
			out = append(out, netip.MustParsePrefix(s))
		}
		return out
	}
	cases := []struct {
		name    string
		trusted []netip.Prefix
		peer    string
		xff     []string
		want    string
	}{
		{"no proxies, no header", nil, "203.0.113.5:4000", nil, "203.0.113.5"},
		{"no proxies, spoofed header", nil, "203.0.113.5:4000", []string{"198.51.100.1"}, "203.0.113.5"},
		{"no proxies, loopback peer spoofing", nil, "127.0.0.1:4000", []string{"198.51.100.1"}, "127.0.0.1"},
		{"untrusted peer", prefixes("127.0.0.1/32"), "203.0.113.5:4000", []string{"198.51.100.1"}, "203.0.113.5"},
		{"trusted proxy", prefixes("127.0.0.1/32"), "127.0.0.1:4000", []string{"198.51.100.1"}, "198.51.100.1"},
		{"trusted proxy, client spoofs a hop", prefixes("127.0.0.1/32"), "127.0.0.1:4000", []string{"10.0.0.1, 198.51.100.1"}, "198.51.100.1"},
		{"chain of trusted proxies", prefixes("127.0.0.1/32", "10.1.0.0/16"), "127.0.0.1:4000", []string{"198.51.100.1, 10.1.2.3"}, "198.51.100.1"},
		{"several header lines", prefixes("127.0.0.1/32"), "127.0.0.1:4000", []string{"192.0.2.9", "198.51.100.1"}, "198.51.100.1"},
		{"trusted proxy, no header", prefixes("127.0.0.1/32"), "127.0.0.1:4000", nil, "127.0.0.1"},
		{"trusted proxy, garbage hop", prefixes("127.0.0.1/32"), "127.0.0.1:4000", []string{"198.51.100.1, nonsense"}, "127.0.0.1"},
		{"ipv6 client through proxy", prefixes("127.0.0.1/32"), "127.0.0.1:4000", []string{"2001:db8::7"}, "2001:db8::7"},
		{"mapped ipv4 peer", prefixes("127.0.0.1/32"), "[::ffff:127.0.0.1]:4000", []string{"198.51.100.1"}, "198.51.100.1"},
	}
	for _, c := range cases {
		s := &Server{trustedProxies: c.trusted}
		r := httptest.NewRequest("GET", "/api/v1/healthz", nil)
		r.RemoteAddr = c.peer
		for _, v := range c.xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		if got := s.clientIP(r); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}
