// Package web serves DRADIS's pages and assets, and holds the HTTP middleware every request
// passes through.
package web

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"runtime"
	"strings"

	"github.com/hotwaffles-lol/dradis/internal/config"
)

// HostCheck rejects requests whose Host header isn't baseURL's host, with 421 Misdirected
// Request. This blocks DNS rebinding, where a hostile site points its own domain at the
// server's address (127.0.0.1, a tailnet IP) and reads responses as same-origin.
//
// There are no exemptions, including for health checks: they must send the right Host.
// baseURL must already be normalised by config.Load.
func HostCheck(baseURL url.URL, next http.Handler) http.Handler {
	want := baseURL.Host
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if config.CanonicalHost(baseURL.Scheme, r.Host) != want {
			http.Error(w, "Misdirected request", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Security headers sent on every response. See docs/design.md, "Hard rules" and "Security
// defaults". Changing the CSP is a design decision, not a fix: loosen it only with a design
// doc update and a test.
const (
	// Everything from DRADIS's own origin only; no plugins, no framing, no <base> hijacking,
	// forms post only to DRADIS. No inline scripts or styles, because 'self' excludes them.
	// Trusted Types: DOM sinks that parse strings as HTML or script refuse plain strings, and
	// the only policy allowed is "dradis" (assets/static/app.js, for the worker's URL). Never
	// add 'allow-duplicates' or a "default" policy: either would let other code mint trusted
	// values. Browsers without Trusted Types ignore both directives.
	contentSecurityPolicy = "default-src 'self'; base-uri 'none'; form-action 'self'; " +
		"frame-ancestors 'none'; object-src 'none'; require-trusted-types-for 'script'; " +
		"trusted-types dradis"
	// Deny powerful features DRADIS doesn't use. Passkeys (publickey-credentials-*) are left
	// at their default, which allows DRADIS's own origin.
	permissionsPolicy = "accelerometer=(), camera=(), geolocation=(), gyroscope=(), " +
		"magnetometer=(), microphone=(), payment=(), usb=()"
)

// SecurityHeaders sets DRADIS's security headers on every response, before the handler runs,
// so error responses get them too.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w.Header())
		next.ServeHTTP(w, r)
	})
}

func setSecurityHeaders(h http.Header) {
	h.Set("Content-Security-Policy", contentSecurityPolicy)
	h.Set("X-Content-Type-Options", "nosniff")
	// Don't tell other sites which DRADIS page a link was clicked from.
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Permissions-Policy", permissionsPolicy)
}

// Recover turns a panic in next into a 500 and an error log with the route and the stack's
// function names and lines.
// Without it, net/http recovers the panic itself and drops the connection, so the client gets
// no response and the request log gets no line.
//
// It logs a fixed message, never the panic value, which can contain request data (hard rule
// 4). Before sending the 500 it clears every header next set (a half-built response may have
// set a cookie, say) and sets the security headers again.
//
// If next had already started the response, a 500 can't be sent; Recover logs and then
// panics with http.ErrAbortHandler, so net/http cuts the connection rather than leave a
// truncated page looking complete. A panic with http.ErrAbortHandler from next is passed on
// untouched: handlers use it on purpose to abort a response.
func Recover(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tracker := &startTracker{ResponseWriter: w}
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			// errorlint wants errors.Is, but net/http recognises the abort sentinel only by ==.
			// errors.Is would also match a wrapped sentinel, which we'd re-panic silently while
			// net/http logged it as a real crash. Matching with == keeps the two in step.
			//nolint:errorlint // must match net/http's own == check, see above
			if v == http.ErrAbortHandler {
				panic(v)
			}
			logger.Error("handler panicked", "route", r.Pattern,
				"response_started", tracker.started, "stack", stackFrames())
			if tracker.started {
				panic(http.ErrAbortHandler)
			}
			h := w.Header()
			clear(h)
			setSecurityHeaders(h)
			http.Error(w, "Internal server error", http.StatusInternalServerError)
		}()
		next.ServeHTTP(tracker, r)
	})
}

// maxStackFrames bounds the logged stack. 32 frames covers net/http, the middleware chain and
// a deep handler with room to spare.
const maxStackFrames = 32

// stackFrames returns the calling goroutine's stack as "function file:line" lines.
// debug.Stack would also print each call's argument words, and numeric arguments (a user's
// coordinates, say) appear there as raw values, which hard rule 4 forbids logging.
func stackFrames() string {
	pcs := make([]uintptr, maxStackFrames)
	// Skip runtime.Callers and stackFrames itself.
	frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs)])
	var b strings.Builder
	for {
		frame, more := frames.Next()
		fmt.Fprintf(&b, "%s %s:%d\n", frame.Function, frame.File, frame.Line)
		if !more {
			return b.String()
		}
	}
}

// startTracker records whether the response has started, i.e. the status line has been sent
// and headers can no longer change.
type startTracker struct {
	http.ResponseWriter
	started bool
}

func (t *startTracker) WriteHeader(status int) {
	// 1xx responses (e.g. 103 Early Hints) don't start the final response.
	if status >= http.StatusOK {
		t.started = true
	}
	t.ResponseWriter.WriteHeader(status)
}

func (t *startTracker) Write(b []byte) (int, error) {
	t.started = true
	return t.ResponseWriter.Write(b)
}

// FlushError flushes the underlying writer. Flushing sends the status line, so it starts the
// response. http.ResponseController calls this before trying Unwrap; without it a flush would
// go past the tracker unseen.
func (t *startTracker) FlushError() error {
	t.started = true
	return http.NewResponseController(t.ResponseWriter).Flush()
}

// Unwrap lets http.ResponseController reach the underlying writer for everything else
// (deadlines, hijacking).
func (t *startTracker) Unwrap() http.ResponseWriter {
	return t.ResponseWriter
}
