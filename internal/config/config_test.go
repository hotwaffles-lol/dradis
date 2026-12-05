package config

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// env builds a lookup function from a map, standing in for os.LookupEnv.
func env(vars map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := vars[key]
		return v, ok
	}
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ListenAddr != "127.0.0.1:8080" {
		t.Errorf("ListenAddr = %q, want 127.0.0.1:8080", cfg.ListenAddr)
	}
	wantDir, err := filepath.Abs("data")
	if err != nil {
		t.Fatalf("Abs: %v", err)
	}
	if cfg.DataDir != wantDir {
		t.Errorf("DataDir = %q, want %q", cfg.DataDir, wantDir)
	}
	if got := cfg.BaseURL.String(); got != "http://127.0.0.1:8080" {
		t.Errorf("BaseURL = %q, want http://127.0.0.1:8080", got)
	}
	if cfg.BasePath != "" {
		t.Errorf("BasePath = %q, want empty (served at the root)", cfg.BasePath)
	}
	if len(cfg.TrustedProxies) != 0 {
		t.Errorf("TrustedProxies = %v, want none", cfg.TrustedProxies)
	}
	if w := cfg.Warnings(); len(w) != 0 {
		t.Errorf("Warnings = %v, want none for defaults", w)
	}
}

func TestLoadOverrides(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "d")
	cfg, err := Load(env(map[string]string{
		envListen:         "100.64.1.2:9000",
		envDataDir:        dataDir,
		envBaseURL:        "https://dradis.example.ts.net",
		envTrustedProxies: "127.0.0.1, 10.0.0.0/8,::1",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ListenAddr != "100.64.1.2:9000" {
		t.Errorf("ListenAddr = %q", cfg.ListenAddr)
	}
	if cfg.DataDir != dataDir {
		t.Errorf("DataDir = %q, want %q", cfg.DataDir, dataDir)
	}
	if got := cfg.BaseURL.String(); got != "https://dradis.example.ts.net" {
		t.Errorf("BaseURL = %q", got)
	}
	want := []netip.Prefix{
		netip.MustParsePrefix("127.0.0.1/32"),
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("::1/128"),
	}
	if !slices.Equal(cfg.TrustedProxies, want) {
		t.Errorf("TrustedProxies = %v, want %v", cfg.TrustedProxies, want)
	}
}

// An empty variable is treated as unset, so `DRADIS_LISTEN=` in a Compose file means "default".
func TestLoadEmptyMeansDefault(t *testing.T) {
	cfg, err := Load(env(map[string]string{envListen: "", envBaseURL: ""}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ListenAddr != defaultListen {
		t.Errorf("ListenAddr = %q, want default", cfg.ListenAddr)
	}
}

func TestLoadRelativeDataDirBecomesAbsolute(t *testing.T) {
	cfg, err := Load(env(map[string]string{envDataDir: "some/rel"}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !filepath.IsAbs(cfg.DataDir) {
		t.Errorf("DataDir = %q, want absolute", cfg.DataDir)
	}
}

// Host checks compare against the Host header, which omits the scheme's default port.
func TestLoadBaseURLDropsDefaultPortAndTrailingSlash(t *testing.T) {
	tests := map[string]string{
		"https://dradis.example:443/": "https://dradis.example",
		"http://dradis.local:80":      "http://dradis.local",
		"https://dradis.example:8443": "https://dradis.example:8443",
		"HTTPS://Dradis.Example":      "https://dradis.example",
	}
	for input, want := range tests {
		t.Run(input, func(t *testing.T) {
			cfg, err := Load(env(map[string]string{envBaseURL: input}))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := cfg.BaseURL.String(); got != want {
				t.Errorf("BaseURL = %q, want %q", got, want)
			}
		})
	}
}

func TestLoadRejects(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	tests := []struct {
		name    string
		key     string
		value   string
		wantMsg string
	}{
		{"listen without port", envListen, "127.0.0.1", envListen},
		{"listen bad port", envListen, "127.0.0.1:http", envListen},
		{"listen port zero", envListen, "127.0.0.1:0", envListen},
		{"listen port too big", envListen, "127.0.0.1:70000", envListen},
		{"listen hostname", envListen, "example.com:8080", envListen},
		{"base URL not a URL", envBaseURL, "::not a url", envBaseURL},
		{"base URL ftp", envBaseURL, "ftp://dradis.example", envBaseURL},
		{"base URL no host", envBaseURL, "https://", envBaseURL},
		{"base URL relative", envBaseURL, "dradis.example", envBaseURL},
		{"base URL dot segment", envBaseURL, "https://example.com/a/../b", envBaseURL},
		{"base URL single dot", envBaseURL, "https://example.com/./a", envBaseURL},
		{"base URL empty segment", envBaseURL, "https://example.com/a//b", envBaseURL},
		{"base URL encoded slash", envBaseURL, "https://example.com/a%2Fb", envBaseURL},
		{"base URL space", envBaseURL, "https://example.com/a%20b", envBaseURL},
		{"base URL with query", envBaseURL, "https://example.com/?a=1", envBaseURL},
		{"base URL with fragment", envBaseURL, "https://example.com/#x", envBaseURL},
		{"base URL with userinfo", envBaseURL, "https://u:p@example.com", envBaseURL},
		{"base URL bad port", envBaseURL, "https://example.com:99999", envBaseURL},
		{"proxy not an IP", envTrustedProxies, "caddy", envTrustedProxies},
		{"proxy bad CIDR", envTrustedProxies, "10.0.0.0/33", envTrustedProxies},
		{"proxy empty entry", envTrustedProxies, "10.0.0.1,,10.0.0.2", envTrustedProxies},
		{"data dir is a file", envDataDir, file, envDataDir},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(env(map[string]string{tt.key: tt.value}))
			if err == nil {
				t.Fatalf("Load(%s=%q) succeeded, want error", tt.key, tt.value)
			}
			if !strings.Contains(err.Error(), tt.wantMsg) {
				t.Errorf("error %q doesn't name %s", err, tt.wantMsg)
			}
		})
	}
}

// Offline support and passkeys need a secure context: HTTPS, or plain HTTP on localhost only.
func TestWarningsForPlainHTTP(t *testing.T) {
	tests := map[string]bool{
		"http://127.0.0.1:8080":         false,
		"http://127.5.5.5:8080":         false,
		"http://localhost:8080":         false,
		"http://[::1]:8080":             false,
		"https://dradis.example":        false,
		"http://100.64.1.2:8080":        true,
		"http://dradis.example.ts.net":  true,
		"http://localhost.evil.example": true,
	}
	for baseURL, wantWarning := range tests {
		t.Run(baseURL, func(t *testing.T) {
			cfg, err := Load(env(map[string]string{envBaseURL: baseURL}))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := len(cfg.Warnings()) > 0; got != wantWarning {
				t.Errorf("warning = %v, want %v (warnings: %v)", got, wantWarning, cfg.Warnings())
			}
		})
	}
}

func TestLoadBaseURLSubPath(t *testing.T) {
	tests := []struct {
		input, wantURL, wantPath string
	}{
		{"https://example.com/dradis", "https://example.com/dradis", "/dradis"},
		{"https://example.com/dradis/", "https://example.com/dradis", "/dradis"},
		{
			"https://example.com/apps/Start-Page_1",
			"https://example.com/apps/Start-Page_1",
			"/apps/Start-Page_1",
		},
		{"https://example.com:443/dradis", "https://example.com/dradis", "/dradis"},
		{"https://example.com/", "https://example.com", ""},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			cfg, err := Load(env(map[string]string{envBaseURL: tt.input}))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := cfg.BaseURL.String(); got != tt.wantURL {
				t.Errorf("BaseURL = %q, want %q", got, tt.wantURL)
			}
			if cfg.BasePath != tt.wantPath {
				t.Errorf("BasePath = %q, want %q", cfg.BasePath, tt.wantPath)
			}
		})
	}
}

// When DRADIS listens on loopback and the base URL is plain http on loopback, browsers reach it
// directly, so the ports must match; otherwise every request fails the Host check with 421.
func TestWarningsForPortMismatch(t *testing.T) {
	tests := []struct {
		listen, baseURL string
		wantWarning     bool
	}{
		{"127.0.0.1:8080", "http://127.0.0.1:8080", false},
		{"127.0.0.1:9090", "http://127.0.0.1:9090", false},
		{"127.0.0.1:9090", "http://localhost:9090", false},
		{"[::1]:9090", "http://[::1]:9090/dradis", false},
		{"127.0.0.1:80", "http://127.0.0.1", false},
		// https means a proxy in front (DRADIS has no TLS): any port is fine.
		{"127.0.0.1:443", "https://localhost", false},
		{"127.0.0.1:80", "https://localhost", false},
		// Listening on all interfaces may be Docker mapping another host port: no warning.
		{"0.0.0.0:8080", "http://localhost:3000", false},
		{":8080", "http://localhost:3000", false},
		{"127.0.0.1:9090", "http://127.0.0.1:8080", true},
		{"127.0.0.1:9090", "http://localhost:8080", true},
		{"127.0.0.1:9090", "http://127.0.0.1", true},
		// A non-loopback base URL may be a proxy in front, on any port: no warning.
		{"127.0.0.1:9090", "https://dradis.example", false},
		{"127.0.0.1:9090", "https://dradis.example:8443", false},
	}
	for _, tt := range tests {
		t.Run(tt.listen+" "+tt.baseURL, func(t *testing.T) {
			cfg, err := Load(env(map[string]string{envListen: tt.listen, envBaseURL: tt.baseURL}))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			warned := slices.ContainsFunc(cfg.Warnings(), func(w string) bool {
				return strings.Contains(w, envListen)
			})
			if warned != tt.wantWarning {
				t.Errorf("port warning = %v, want %v (warnings: %v)",
					warned, tt.wantWarning, cfg.Warnings())
			}
		})
	}
}

// FuzzLoad feeds arbitrary listen addresses and base URLs to Load. It must never panic, and
// an accepted base URL must be stable: loading its normalised form gives the same result.
func FuzzLoad(f *testing.F) {
	for _, seed := range [][2]string{
		{"127.0.0.1:8080", "http://127.0.0.1:8080"},
		{":443", "https://Example.COM:443/dradis/"},
		{"[::1]:9090", "http://[::1]:9090"},
		{"localhost:1", "https://example.com/a/b"},
		{"127.0.0.1:0", "http://example.com:/x"},
		{"bad", "ftp://example.com"},
		{"127.0.0.1:65536", "https://[fe80::1%25en0]/"},
	} {
		f.Add(seed[0], seed[1])
	}
	f.Fuzz(func(t *testing.T, listen, baseURL string) {
		cfg, err := Load(env(map[string]string{envListen: listen, envBaseURL: baseURL}))
		if err != nil {
			return
		}
		cfg.Warnings()
		again, err := Load(env(map[string]string{envListen: listen,
			envBaseURL: cfg.BaseURL.String()}))
		if err != nil {
			t.Fatalf("normalised base URL %q rejected: %v", cfg.BaseURL.String(), err)
		}
		if again.BaseURL != cfg.BaseURL || again.BasePath != cfg.BasePath {
			t.Fatalf("normalising %q isn't stable: %+v, then %+v",
				baseURL, cfg.BaseURL, again.BaseURL)
		}
	})
}

// FuzzCanonicalHost checks normalisation is idempotent, so a Host header and the base URL
// compare equal however many times either was normalised.
func FuzzCanonicalHost(f *testing.F) {
	for _, seed := range []string{
		"example.com", "Example.COM:443", "example.com:80", "[::1]:80", "[FE80::1%en0]:443",
		"example.com:", ":80", "",
	} {
		f.Add(true, seed)
	}
	f.Fuzz(func(t *testing.T, https bool, hostport string) {
		scheme := "http"
		if https {
			scheme = "https"
		}
		once := CanonicalHost(scheme, hostport)
		if twice := CanonicalHost(scheme, once); twice != once {
			t.Fatalf("CanonicalHost(%q) = %q, then %q", hostport, once, twice)
		}
	})
}
