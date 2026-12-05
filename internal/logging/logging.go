// Package logging sets up DRADIS's structured logs and keeps private data out of them.
//
// Hard rule: private data is never logged (docs/design.md, "Logging"). This package supplies
// the pieces that make that the default rather than a matter of care:
//
//   - Secret, for tokens, session IDs and invite links: redacted in logs, fmt and JSON.
//   - UserURL, for URLs users save: redacted in logs.
//   - Requests, a middleware that logs only the method, matched route pattern, status and
//     duration. Never the actual path, query string, headers or body.
package logging

import (
	"io"
	"log/slog"
	"net/http"
	"time"
)

const (
	redacted = "[redacted]"
	// unmatchedRoute stands in for the route when no pattern matched (e.g. a 404), because
	// the raw path could contain anything.
	unmatchedRoute = "unmatched"
	// otherMethod stands in for non-standard HTTP methods, which are client-controlled text.
	otherMethod = "OTHER"
)

// New returns a logger writing JSON lines to w at Info level and above, with UTC timestamps
// (like every stored instant), so logs from servers in different zones line up.
func New(w io.Writer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{ReplaceAttr: utcTime}))
}

func utcTime(groups []string, a slog.Attr) slog.Attr {
	if a.Key == slog.TimeKey && len(groups) == 0 && a.Value.Kind() == slog.KindTime {
		a.Value = slog.TimeValue(a.Value.Time().UTC())
	}
	return a
}

// Secret holds a value that must never appear in logs or output: API tokens, session IDs,
// invite and setup links. It prints as "[redacted]" via slog, fmt (every verb) and JSON.
// Call Reveal to get the value, only where it is actually needed.
type Secret struct {
	// A func rather than a string: fmt prints unexported string fields of a struct when
	// formatting the struct that contains it, but prints a func only as an address.
	reveal func() string
}

// NewSecret wraps value.
func NewSecret(value string) Secret {
	return Secret{reveal: func() string { return value }}
}

// Reveal returns the wrapped value. Never pass the result to a logger or an error message.
func (s Secret) Reveal() string {
	if s.reveal == nil {
		return ""
	}
	return s.reveal()
}

// LogValue redacts the secret in slog output.
func (Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// String redacts the secret in fmt's %s and %v.
func (Secret) String() string { return redacted }

// GoString redacts the secret in fmt's %#v.
func (Secret) GoString() string { return redacted }

// MarshalJSON redacts the secret in JSON output.
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// UserURL is a URL a user saved (bookmark, read-later item). Together these amount to browsing
// history, so they are redacted in logs.
//
// Unlike Secret, UserURL is a plain string type because it is rendered back to its owner in
// pages and API responses. That means fmt prints it in full: never put one in an error message.
type UserURL string

// LogValue redacts the URL in slog output.
func (UserURL) LogValue() slog.Value { return slog.StringValue(redacted) }

// isStandardMethod reports whether method is a standard HTTP method, which is logged as-is;
// anything else is logged as otherMethod.
func isStandardMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodOptions, http.MethodConnect, http.MethodTrace:
		return true
	}
	return false
}

// Requests logs one line per request: method, matched route pattern, status and duration.
//
// The route comes from r.Pattern, which http.ServeMux sets on the request it is given. That
// only reaches this middleware if routes are registered on a mux this middleware wraps
// directly; wrappers that copy the request (such as http.StripPrefix) hide it.
func Requests(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(recorder, r)

		method := r.Method
		if !isStandardMethod(method) {
			method = otherMethod
		}
		route := r.Pattern
		if route == "" {
			route = unmatchedRoute
		}
		level := slog.LevelInfo
		if recorder.status >= http.StatusInternalServerError {
			level = slog.LevelError
		}
		logger.LogAttrs(r.Context(), level, "request",
			slog.String("method", method),
			slog.String("route", route),
			slog.Int("status", recorder.status),
			slog.Float64("duration_ms", float64(time.Since(start).Microseconds())/1000),
		)
	})
}

// statusRecorder captures the status code a handler sends.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(status int) {
	if !r.wroteHeader {
		r.status = status
		r.wroteHeader = true
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	r.wroteHeader = true
	return r.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the underlying writer (flushing, deadlines).
func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}
