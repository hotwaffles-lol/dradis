// Package config loads DRADIS's settings from environment variables and validates them, so a
// bad setting stops startup with a clear message instead of failing later.
//
// Variables (an empty value counts as unset):
//
//	DRADIS_LISTEN           address to listen on, host:port (default 127.0.0.1:8080). Host is
//	                        an IP, "localhost", or empty for all interfaces.
//	DRADIS_DATA_DIR         where the database lives (default ./data, made absolute).
//	DRADIS_BASE_URL         the URL people use to reach DRADIS, scheme and host only (default
//	                        http://127.0.0.1:8080). Requests for any other host are rejected.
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
	// BaseURL is normalised to scheme://host[:port]: lowercase, no path, and no port when the
	// port is the scheme's default, so its Host matches browsers' Host headers exactly.
	BaseURL        *url.URL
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
	return warnings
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

var defaultPorts = map[string]string{"http": "80", "https": "443"}

func parseBaseURL(value string) (*url.URL, error) {
	u, err := url.Parse(value)
	if err != nil {
		return nil, fmt.Errorf("not a valid URL: %w", err)
	}
	if _, ok := defaultPorts[u.Scheme]; !ok {
		return nil, fmt.Errorf("must start with http:// or https://, got %q", value)
	}
	if u.Hostname() == "" {
		return nil, fmt.Errorf("has no host: %q", value)
	}
	if u.User != nil {
		return nil, errors.New("must not contain a username or password")
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		// Serving under a sub-path would need every link and the service worker scope to
		// account for it; not supported.
		return nil, fmt.Errorf("must be scheme and host only, without a path, query or "+
			"fragment, got %q", value)
	}

	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port != "" {
		if err := checkPort(port); err != nil {
			return nil, err
		}
	}
	if port == "" || port == defaultPorts[u.Scheme] {
		if strings.Contains(host, ":") { // IPv6 literal
			host = "[" + host + "]"
		}
	} else {
		host = net.JoinHostPort(host, port)
	}
	return &url.URL{Scheme: u.Scheme, Host: host}, nil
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
