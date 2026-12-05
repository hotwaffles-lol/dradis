package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

var okHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
})

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return u
}

func TestHostCheck(t *testing.T) {
	tests := []struct {
		baseURL string
		host    string
		want    int
	}{
		{"https://dradis.example", "dradis.example", http.StatusOK},
		{"https://dradis.example", "DRADIS.example", http.StatusOK},
		// Some clients send the default port explicitly.
		{"https://dradis.example", "dradis.example:443", http.StatusOK},
		{"http://127.0.0.1:8080", "127.0.0.1:8080", http.StatusOK},
		{"https://example.com/dradis", "example.com", http.StatusOK},
		{"http://[::1]:8080", "[::1]:8080", http.StatusOK},

		{"https://dradis.example", "evil.example", http.StatusMisdirectedRequest},
		{"https://dradis.example", "dradis.example.evil.example", http.StatusMisdirectedRequest},
		{"https://dradis.example", "dradis.example:8443", http.StatusMisdirectedRequest},
		// :80 is not the default port for https.
		{"https://dradis.example", "dradis.example:80", http.StatusMisdirectedRequest},
		{"http://127.0.0.1:8080", "127.0.0.1", http.StatusMisdirectedRequest},
		// DNS rebinding: an attacker's domain pointed at the loopback address.
		{"http://127.0.0.1:8080", "rebind.evil.example:8080", http.StatusMisdirectedRequest},
		{"http://127.0.0.1:8080", "localhost:8080", http.StatusMisdirectedRequest},
		{"https://dradis.example", "", http.StatusMisdirectedRequest},
	}
	for _, tt := range tests {
		t.Run(tt.baseURL+" "+tt.host, func(t *testing.T) {
			handler := HostCheck(mustURL(t, tt.baseURL), okHandler)
			req := httptest.NewRequest("GET", "/", nil)
			req.Host = tt.host
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Errorf("Host %q against %s: status = %d, want %d",
					tt.host, tt.baseURL, rec.Code, tt.want)
			}
		})
	}
}

func TestSecurityHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	SecurityHeaders(okHandler).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))

	want := map[string]string{
		"Content-Security-Policy": "default-src 'self'; base-uri 'none'; " +
			"form-action 'self'; frame-ancestors 'none'; object-src 'none'",
		"X-Content-Type-Options":     "nosniff",
		"Referrer-Policy":            "no-referrer",
		"Cross-Origin-Opener-Policy": "same-origin",
		"Permissions-Policy": "accelerometer=(), camera=(), geolocation=(), gyroscope=(), " +
			"magnetometer=(), microphone=(), payment=(), usb=()",
	}
	for name, value := range want {
		if got := rec.Header().Get(name); got != value {
			t.Errorf("%s = %q, want %q", name, got, value)
		}
	}
}

// Headers must also be present when the handler fails or the host check rejects the request.
func TestSecurityHeadersOnErrors(t *testing.T) {
	failing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	rec := httptest.NewRecorder()
	SecurityHeaders(failing).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Error("CSP missing on a 500 response")
	}

	rec = httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	req.Host = "evil.example"
	handler := SecurityHeaders(HostCheck(mustURL(t, "https://dradis.example"), okHandler))
	handler.ServeHTTP(rec, req)
	csp := rec.Header().Get("Content-Security-Policy")
	if rec.Code != http.StatusMisdirectedRequest || csp == "" {
		t.Errorf("status %d, CSP %q; want 421 with CSP", rec.Code, csp)
	}
}
