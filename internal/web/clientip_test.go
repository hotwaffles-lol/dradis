package web

import (
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestClientIP(t *testing.T) {
	proxies := []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("fd00::/8"),
	}
	tests := []struct {
		name       string
		trusted    []netip.Prefix
		remoteAddr string
		xff        []string // one element per X-Forwarded-For header line
		want       string
	}{
		{"no proxies, no header", nil, "203.0.113.5:4000", nil, "203.0.113.5"},
		{"untrusted peer forges header", proxies, "203.0.113.5:4000",
			[]string{"198.51.100.1"}, "203.0.113.5"},
		{"no proxies configured, header ignored", nil, "10.0.0.2:4000",
			[]string{"198.51.100.1"}, "10.0.0.2"},
		{"trusted peer, client from header", proxies, "10.0.0.2:4000",
			[]string{"198.51.100.1"}, "198.51.100.1"},
		// The client can put anything on the left; only the right-most untrusted entry was
		// written by a proxy we trust.
		{"trusted peer, forged entries on the left", proxies, "10.0.0.2:4000",
			[]string{"1.1.1.1, 198.51.100.1"}, "198.51.100.1"},
		{"chained trusted proxies skipped", proxies, "10.0.0.2:4000",
			[]string{"198.51.100.1, 10.0.0.9, 10.0.0.8"}, "198.51.100.1"},
		{"multiple header lines read in order", proxies, "10.0.0.2:4000",
			[]string{"1.1.1.1", "198.51.100.1, 10.0.0.9"}, "198.51.100.1"},
		{"spaces around entries", proxies, "10.0.0.2:4000",
			[]string{"  198.51.100.1  ,10.0.0.9 "}, "198.51.100.1"},
		{"trusted peer, no header", proxies, "10.0.0.2:4000", nil, "10.0.0.2"},
		{"trusted peer, empty header", proxies, "10.0.0.2:4000", []string{""}, "10.0.0.2"},
		{"every entry trusted, left-most wins", proxies, "10.0.0.2:4000",
			[]string{"10.0.0.7, 10.0.0.9"}, "10.0.0.7"},
		{"malformed entry falls back to peer", proxies, "10.0.0.2:4000",
			[]string{"198.51.100.1, not-an-ip"}, "10.0.0.2"},
		{"entry with a port is malformed", proxies, "10.0.0.2:4000",
			[]string{"198.51.100.1:5555"}, "10.0.0.2"},
		{"empty entry is malformed", proxies, "10.0.0.2:4000",
			[]string{"198.51.100.1,,10.0.0.9"}, "10.0.0.2"},
		// Malformed entries to the left of the answer are never reached.
		{"garbage left of the client is ignored", proxies, "10.0.0.2:4000",
			[]string{"not-an-ip, 198.51.100.1"}, "198.51.100.1"},
		{"IPv6 peer, no proxies", nil, "[2001:db8::1]:4000", nil, "2001:db8::1"},
		{"IPv6 trusted peer, IPv6 client", proxies, "[fd00::2]:4000",
			[]string{"2001:db8::1, fd00::3"}, "2001:db8::1"},
		{"IPv4-mapped peer matches IPv4 range", proxies, "[::ffff:10.0.0.2]:4000",
			[]string{"198.51.100.1"}, "198.51.100.1"},
		{"IPv4-mapped client is unmapped", nil, "[::ffff:203.0.113.5]:4000", nil, "203.0.113.5"},
		{"zone is dropped", nil, "[fe80::1%eth0]:4000", nil, "fe80::1"},
		{"unparseable peer", proxies, "@", []string{"198.51.100.1"}, "invalid IP"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
			req.RemoteAddr = tt.remoteAddr
			for _, line := range tt.xff {
				req.Header.Add("X-Forwarded-For", line)
			}
			got := NewClientIPResolver(tt.trusted).ClientIP(req)
			if got.String() != tt.want {
				t.Errorf("ClientIP = %s, want %s", got, tt.want)
			}
		})
	}
}

// FuzzClientIP sends arbitrary peer addresses and X-Forwarded-For values from a trusted
// proxy range. The result must be the peer itself or an address that appears in the header:
// the resolver must never invent one.
func FuzzClientIP(f *testing.F) {
	for _, seed := range [][2]string{
		{"10.0.0.2:4000", "198.51.100.1"},
		{"10.0.0.2:4000", "198.51.100.1, 10.0.0.3"},
		{"[fd00::1]:4000", "2001:db8::1,  ::ffff:10.0.0.4"},
		{"10.0.0.2:4000", "198.51.100.1:80"},
		{"203.0.113.5:4000", "10.0.0.9"},
		{"@unix", "198.51.100.1"},
		{"10.0.0.2:4000", ",,"},
	} {
		f.Add(seed[0], seed[1])
	}
	resolver := NewClientIPResolver([]netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("fd00::/8"),
	})
	f.Fuzz(func(t *testing.T, remoteAddr, xff string) {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		req.RemoteAddr = remoteAddr
		req.Header.Set(forwardedForHeader, xff)
		got := resolver.ClientIP(req)

		peer := parsePeer(remoteAddr)
		if got == peer {
			return
		}
		for _, entry := range strings.Split(xff, ",") {
			addr, err := netip.ParseAddr(strings.TrimSpace(entry))
			if err == nil && normalise(addr) == got {
				return
			}
		}
		t.Fatalf("ClientIP = %v: neither the peer %v nor in X-Forwarded-For %q", got, peer, xff)
	})
}
