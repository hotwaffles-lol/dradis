package web

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/hotwaffles-lol/dradis/internal/logging"
)

var okHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
})

func mustURL(t *testing.T, raw string) url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return *u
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
			req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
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
	SecurityHeaders(okHandler).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(),
		"GET", "/", nil))

	want := map[string]string{
		"Content-Security-Policy": "default-src 'self'; base-uri 'none'; " +
			"form-action 'self'; frame-ancestors 'none'; object-src 'none'; " +
			"require-trusted-types-for 'script'; trusted-types dradis",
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
	SecurityHeaders(failing).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(),
		"GET", "/", nil))
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Error("CSP missing on a 500 response")
	}

	rec = httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	req.Host = "evil.example"
	handler := SecurityHeaders(HostCheck(mustURL(t, "https://dradis.example"), okHandler))
	handler.ServeHTTP(rec, req)
	csp := rec.Header().Get("Content-Security-Policy")
	if rec.Code != http.StatusMisdirectedRequest || csp == "" {
		t.Errorf("status %d, CSP %q; want 421 with CSP", rec.Code, csp)
	}
}

func TestRecoverAbortHandlerPassesThrough(t *testing.T) {
	var logs bytes.Buffer
	aborting := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic(http.ErrAbortHandler)
	})
	got := recoverPanic(func() {
		Recover(logging.New(&logs), aborting).ServeHTTP(
			httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
	})
	if !isAbort(got) {
		t.Errorf("panic = %v, want http.ErrAbortHandler", got)
	}
	if logs.Len() != 0 {
		t.Errorf("deliberate abort was logged: %s", logs.String())
	}
}

// Once the body has started, a 500 can't be sent; the connection must be cut instead.
func TestRecoverAfterResponseStarted(t *testing.T) {
	var logs bytes.Buffer
	partial := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := w.Write([]byte("partial output")); err != nil {
			t.Errorf("write: %v", err)
		}
		panic("boom")
	})
	rec := httptest.NewRecorder()
	got := recoverPanic(func() {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		Recover(logging.New(&logs), partial).ServeHTTP(rec, req)
	})
	if !isAbort(got) {
		t.Errorf("panic = %v, want http.ErrAbortHandler", got)
	}
	if strings.Contains(rec.Body.String(), "Internal server error") {
		t.Errorf("500 text appended to a started response: %q", rec.Body.String())
	}
	if !strings.Contains(logs.String(), `"response_started":true`) {
		t.Errorf("panic not logged as after-start: %s", logs.String())
	}
}

// Flushing sends the status line, so it starts the response even with no body written.
// http.ResponseController reaches the writer through Unwrap, so the tracker must see it.
func TestRecoverAfterFlush(t *testing.T) {
	var logs bytes.Buffer
	flushed := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("flush: %v", err)
		}
		panic("boom")
	})
	rec := httptest.NewRecorder()
	got := recoverPanic(func() {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		Recover(logging.New(&logs), flushed).ServeHTTP(rec, req)
	})
	if !isAbort(got) {
		t.Errorf("panic = %v, want http.ErrAbortHandler", got)
	}
	if strings.Contains(rec.Body.String(), "Internal server error") {
		t.Errorf("500 text appended to a flushed response: %q", rec.Body.String())
	}
}

// The logged stack must name the panicking function but never include argument values,
// which debug.Stack would print (numbers appear there as raw hex words).
func TestRecoverLogsFramesWithoutArguments(t *testing.T) {
	var logs bytes.Buffer
	Recover(logging.New(&logs), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panicWithNumbers([2]int{0x5eca1, 0x5eca2})
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(),
		"GET", "/", nil))
	if !strings.Contains(logs.String(), "panicWithNumbers") {
		t.Errorf("stack doesn't name the panicking function: %s", logs.String())
	}
	if strings.Contains(logs.String(), "5eca1") {
		t.Errorf("stack includes an argument value: %s", logs.String())
	}
}

// An array argument is passed on the stack, so debug.Stack would print its real values
// (register arguments print as possibly stale "0x...?" words, which wouldn't test anything).
//
//go:noinline
func panicWithNumbers(n [2]int) { panic(n[0]) }

// isAbort reports whether a recovered panic value is http.ErrAbortHandler.
func isAbort(v any) bool {
	err, ok := v.(error)
	return ok && errors.Is(err, http.ErrAbortHandler)
}

// recoverPanic runs f and returns what it panicked with, or nil.
func recoverPanic(f func()) (v any) {
	defer func() { v = recover() }()
	f()
	return nil
}
