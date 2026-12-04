package web

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

const forwardedForHeader = "X-Forwarded-For"

// ClientIPResolver works out the IP address a request really came from, for rate limiting and
// sign-in audit entries. See docs/design.md, "Client IP and proxies".
type ClientIPResolver struct {
	trusted []netip.Prefix
}

// NewClientIPResolver returns a resolver that believes X-Forwarded-For only from peers inside
// trusted (config.Config.TrustedProxies). With no trusted proxies the header is ignored.
func NewClientIPResolver(trusted []netip.Prefix) *ClientIPResolver {
	return &ClientIPResolver{trusted: trusted}
}

// ClientIP returns the request's client address.
//
// If the direct peer isn't a trusted proxy, that's the client: anyone can send
// X-Forwarded-For, so believing it from an untrusted peer would let attackers pick their own
// IP. If the peer is trusted, X-Forwarded-For is read right to left, skipping trusted proxies;
// the first untrusted entry is the client. Entries further left were written by the client
// and are never read. A malformed entry (including one with a port) means the chain can't be
// trusted, so the peer is returned. If every entry is a trusted proxy, the left-most is used.
//
// IPv4-mapped IPv6 addresses are unmapped and zones dropped, so they compare equal to the
// plain address. The result is invalid (netip.Addr{}) only if RemoteAddr isn't an IP, such as
// on a Unix socket; callers must treat that as one shared "unknown" client, not skip limits.
func (c *ClientIPResolver) ClientIP(r *http.Request) netip.Addr {
	peer := parsePeer(r.RemoteAddr)
	if !peer.IsValid() || !c.isTrusted(peer) {
		return peer
	}

	var entries []string
	for _, line := range r.Header.Values(forwardedForHeader) {
		entries = append(entries, strings.Split(line, ",")...)
	}
	client := peer
	for i := len(entries) - 1; i >= 0; i-- {
		addr, err := netip.ParseAddr(strings.TrimSpace(entries[i]))
		if err != nil {
			return peer
		}
		client = normalise(addr)
		if !c.isTrusted(client) {
			return client
		}
	}
	return client
}

func (c *ClientIPResolver) isTrusted(addr netip.Addr) bool {
	for _, prefix := range c.trusted {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// parsePeer parses http.Request.RemoteAddr, which net/http sets to "ip:port" for TCP.
func parsePeer(remoteAddr string) netip.Addr {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return normalise(addr)
}

// normalise makes addresses comparable with prefix.Contains, which is false for zoned
// addresses and for IPv4-mapped IPv6 against IPv4 ranges.
func normalise(addr netip.Addr) netip.Addr {
	return addr.Unmap().WithZone("")
}
