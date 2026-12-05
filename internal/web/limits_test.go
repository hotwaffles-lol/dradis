package web

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hotwaffles-lol/dradis/internal/logging"
)

// readAll is a handler that reads the whole body, reporting 413 if the limit cut it off.
var readAll = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	_, err := io.ReadAll(r.Body)
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, "too large", http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		http.Error(w, "read error", http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusOK)
})

func TestBodyLimits(t *testing.T) {
	tests := []struct {
		name    string
		size    int
		chunked bool // no Content-Length, so only the reader can enforce the limit
		want    int
	}{
		{"at the limit", maxBodyBytes, false, http.StatusOK},
		{"over, declared length", maxBodyBytes + 1, false, http.StatusRequestEntityTooLarge},
		{"at the limit, chunked", maxBodyBytes, true, http.StatusOK},
		{"over, chunked", maxBodyBytes + 1, true, http.StatusRequestEntityTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(),
				"POST", "/", bytes.NewReader(make([]byte, tt.size)))
			if tt.chunked {
				req.ContentLength = -1
			}
			rec := httptest.NewRecorder()
			CapBody(RejectLargeBody(readAll)).ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

// A declared oversize body is refused before the handler runs, even one that never reads it.
func TestRejectLargeBodyBeforeHandler(t *testing.T) {
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true })
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/", strings.NewReader("x"))
	req.ContentLength = maxBodyBytes + 1
	rec := httptest.NewRecorder()
	RejectLargeBody(next).ServeHTTP(rec, req)
	if called || rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("handler called = %v, status = %d; want not called, 413", called, rec.Code)
	}
}

func TestNewHTTPServerLimits(t *testing.T) {
	srv := NewHTTPServer("127.0.0.1:0", http.NotFoundHandler(), logging.New(io.Discard))
	checks := []struct {
		name      string
		got, want time.Duration
	}{
		{"ReadHeaderTimeout", srv.ReadHeaderTimeout, 5 * time.Second},
		{"ReadTimeout", srv.ReadTimeout, 15 * time.Second},
		{"WriteTimeout", srv.WriteTimeout, 30 * time.Second},
		{"IdleTimeout", srv.IdleTimeout, 120 * time.Second},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
	if srv.MaxHeaderBytes != 16<<10 {
		t.Errorf("MaxHeaderBytes = %d, want 16 KiB", srv.MaxHeaderBytes)
	}
	if srv.Addr != "127.0.0.1:0" {
		t.Errorf("Addr = %q", srv.Addr)
	}
}

// net/http's own error log includes client addresses and panic values (which can contain
// request data), so only a fixed message may reach the log.
func TestHTTPServerErrorLogIsFixedMessage(t *testing.T) {
	var buf bytes.Buffer
	srv := NewHTTPServer("127.0.0.1:0", http.NotFoundHandler(), logging.New(&buf))
	srv.ErrorLog.Printf("http: panic serving 203.0.113.5:4000: canary-7f3a9")
	if strings.Contains(buf.String(), "canary") || strings.Contains(buf.String(), "203.0.113.5") {
		t.Fatalf("error log leaked details: %s", buf.String())
	}
	if !strings.Contains(buf.String(), `"msg":"`+httpServerErrorMessage+`"`) ||
		!strings.Contains(buf.String(), `"level":"ERROR"`) {
		t.Errorf("log = %s, want an ERROR with the fixed message", buf.String())
	}
}
