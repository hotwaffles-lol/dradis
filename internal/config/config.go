// Package config loads DRADIS's settings from environment variables and validates them, so a
// bad setting stops startup with a clear message instead of failing later.
//
// Variables (an empty value counts as unset):
//
//	DRADIS_LISTEN           address to listen on, host:port (default 127.0.0.1:8080). Host is
//	                        an IP, "localhost", or empty for all interfaces.
//	DRADIS_DATA_DIR         where the database lives (default ./data, made absolute).
//	DRADIS_BASE_URL         the URL people use to reach DRADIS (default http://127.0.0.1:8080).
//	                        May include a sub-path (https://example.com/dradis); the reverse
//	                        proxy must pass that path through, not strip it. Requests for any
//	                        other host are rejected.
//	DRADIS_TRUSTED_PROXIES  comma-separated IPs or CIDRs of reverse proxies whose
//	                        X-Forwarded-For header is believed (default none).
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const (
	envListen         = "DRADIS_LISTEN"
	envDataDir        = "DRADIS_DATA_DIR"
	envBaseURL        = "DRADIS_BASE_URL"
	envTrustedProxies = "DRADIS_TRUSTED_PROXIES"

	// Loopback only by default: nothing is exposed until someone chooses to expose it.
	defaultListen  = "127.0.0.1:8080"
	defaultDataDir = "data"
	defaultBaseURL = "http://127.0.0.1:8080"
)

// Config is DRADIS's validated configuration.
type Config struct {
	ListenAddr string
	// DataDir is absolute. It may not exist yet; the store creates it.
	DataDir string
	// BaseURL is normalised to scheme://host[:port][/path]: lowercase scheme and host, no port
	// when it's the scheme's default (so Host matches browsers' Host headers exactly), and no
	// trailing slash. A value, not a pointer, so copies of Config can't share and change it.
	BaseURL url.URL
	// BasePath is BaseURL's path: "" when served at the root of the host, otherwise e.g.
	// "/dradis". Every route and link is under it.
	BasePath       string
	TrustedProxies []netip.Prefix
}

// Load reads configuration using lookup (os.LookupEnv in production) and validates it.
// Every error names the variable at fault.
func Load(lookup func(string) (string, bool)) (Config, error) {
	get := func(key, fallback string) string {
		if v, ok := lookup(key); ok && v != "" {
			return v
		}
		return fallback
	}

	var cfg Config
	var err error
	if cfg.ListenAddr, err = parseListen(get(envListen, defaultListen)); err != nil {
		return Config{}, fmt.Errorf("%s: %w", envListen, err)
	}
	if cfg.DataDir, err = parseDataDir(get(envDataDir, defaultDataDir)); err != nil {
		return Config{}, fmt.Errorf("%s: %w", envDataDir, err)
	}
	if cfg.BaseURL, err = parseBaseURL(get(envBaseURL, defaultBaseURL)); err != nil {
		return Config{}, fmt.Errorf("%s: %w", envBaseURL, err)
	}
	cfg.BasePath = cfg.BaseURL.Path
	if cfg.TrustedProxies, err = parseProxies(get(envTrustedProxies, "")); err != nil {
		return Config{}, fmt.Errorf("%s: %w", envTrustedProxies, err)
	}
	return cfg, nil
}

// Warnings returns problems that don't stop startup but will break features.
func (c Config) Warnings() []string {
	var warnings []string
	if c.BaseURL.Scheme == "http" && !isLoopbackHost(c.BaseURL.Hostname()) {
		warnings = append(warnings, envBaseURL+" uses plain http on a non-localhost address: "+
			"browsers only allow offline support and passkeys over https (or on localhost)")
	}
	if c.listenPortMismatch() {
		warnings = append(warnings, envBaseURL+"'s port isn't "+envListen+"'s port; unless "+
			"something forwards between them, every request will be rejected (421)")
	}
	return warnings
}

// listenPortMismatch reports the one case where a port mismatch is almost certainly a
// mistake: DRADIS listens on loopback and the base URL is plain http on loopback, so browsers
// on this machine connect straight to it. Anything else may have something in between on
// another port: an https base URL means a reverse proxy (DRADIS has no TLS), and listening
// on all interfaces may mean Docker mapping a different host port.
func (c Config) listenPortMismatch() bool {
	if c.BaseURL.Scheme != "http" || !isLoopbackHost(c.BaseURL.Hostname()) {
		return false
	}
	listenHost, listenPort, err := net.SplitHostPort(c.ListenAddr)
	if err != nil {
		return false // parseListen already rejected it; Load can't produce this
	}
	if !isLoopbackHost(listenHost) {
		return false
	}
	basePort := c.BaseURL.Port()
	if basePort == "" {
		basePort, _ = defaultPort(c.BaseURL.Scheme)
	}
	return listenPort != basePort
}

func parseListen(value string) (string, error) {
	host, port, err := net.SplitHostPort(value)
	if err != nil {
		return "", fmt.Errorf("want host:port, got %q", value)
	}
	if err := checkPort(port); err != nil {
		return "", err
	}
	if host != "" && host != "localhost" {
		if _, err := netip.ParseAddr(host); err != nil {
			return "", fmt.Errorf("host %q must be an IP address, localhost, or empty", host)
		}
	}
	return value, nil
}

func checkPort(port string) error {
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return fmt.Errorf("port %q must be a number from 1 to 65535", port)
	}
	return nil
}

func parseDataDir(value string) (string, error) {
	dir, err := filepath.Abs(value)
	if err != nil {
		return "", fmt.Errorf("resolve %q: %w", value, err)
	}
	info, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return dir, nil
	}
	if err != nil {
		return "", fmt.Errorf("check %q: %w", dir, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%q exists and is not a directory", dir)
	}
	return dir, nil
}

// defaultPort returns scheme's default port, and false for any scheme DRADIS doesn't serve.
func defaultPort(scheme string) (string, bool) {
	switch scheme {
	case "http":
		return "80", true
	case "https":
		return "443", true
	}
	return "", false
}

// pathSegment allows URL-safe unreserved characters only (RFC 3986), so a base path never
// needs escaping and can be concatenated into links and routes as-is.
var pathSegment = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)

func parseBaseURL(value string) (url.URL, error) {
	u, err := url.Parse(value)
	if err != nil {
		return url.URL{}, fmt.Errorf("not a valid URL: %w", err)
	}
	if _, ok := defaultPort(u.Scheme); !ok {
		return url.URL{}, fmt.Errorf("must start with http:// or https://, got %q", value)
	}
	if u.Hostname() == "" {
		return url.URL{}, fmt.Errorf("has no host: %q", value)
	}
	if u.User != nil {
		return url.URL{}, errors.New("must not contain a username or password")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return url.URL{}, fmt.Errorf("must not contain a query or fragment, got %q", value)
	}
	path, err := parseBasePath(u)
	if err != nil {
		return url.URL{}, err
	}

	if port := u.Port(); port != "" {
		if err := checkPort(port); err != nil {
			return url.URL{}, err
		}
	}
	return url.URL{Scheme: u.Scheme, Host: CanonicalHost(u.Scheme, u.Host), Path: path}, nil
}

// CanonicalHost normalises a host[:port] for comparison: lowercase, and without the port when
// it is scheme's default (browsers omit it from the Host header). Anything it can't split,
// such as a trailing colon with no port, is only lowercased, so it won't match a valid host.
func CanonicalHost(scheme, hostport string) string {
	host, port, err := net.SplitHostPort(hostport)
	if want, _ := defaultPort(scheme); err != nil || port != want {
		return strings.ToLower(hostport)
	}
	host = strings.ToLower(host)
	if strings.Contains(host, ":") { // IPv6 literal
		return "[" + host + "]"
	}
	return host
}

// parseBasePath returns "" for the root, or "/a/b" with no trailing slash.
func parseBasePath(u *url.URL) (string, error) {
	// RawPath is set only when the path contains percent-encoding that changes its meaning.
	if u.RawPath != "" {
		return "", fmt.Errorf("path %q must not contain percent-encoded characters", u.RawPath)
	}
	trimmed := strings.TrimSuffix(u.Path, "/")
	if trimmed == "" {
		return "", nil
	}
	for _, segment := range strings.Split(strings.TrimPrefix(trimmed, "/"), "/") {
		if segment == "." || segment == ".." || !pathSegment.MatchString(segment) {
			return "", fmt.Errorf("path %q may only contain letters, digits and . _ ~ -, "+
				"with no empty, . or .. segments", u.Path)
		}
	}
	return trimmed, nil
}

func parseProxies(value string) ([]netip.Prefix, error) {
	if value == "" {
		return nil, nil
	}
	var prefixes []netip.Prefix
	for _, entry := range strings.Split(value, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			return nil, errors.New("contains an empty entry")
		}
		if strings.Contains(entry, "/") {
			prefix, err := netip.ParsePrefix(entry)
			if err != nil {
				return nil, fmt.Errorf("%q is not a valid CIDR range", entry)
			}
			prefixes = append(prefixes, prefix.Masked())
			continue
		}
		addr, err := netip.ParseAddr(entry)
		if err != nil {
			return nil, fmt.Errorf("%q is not an IP address or CIDR range", entry)
		}
		addr = addr.Unmap()
		prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return prefixes, nil
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}
