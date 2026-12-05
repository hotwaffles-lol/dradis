package web

import (
	"log"
	"log/slog"
	"net/http"
	"time"
)

// Server limits. Conventional starting points for a low-traffic, single-user-ish app; tune
// here. See docs/design.md, "Abuse protection".
const (
	// Slowloris defence: a client must finish sending headers within this time.
	readHeaderTimeout = 5 * time.Second
	// Whole request, body included. Generous for a 1 MiB body on a slow phone connection.
	readTimeout = 15 * time.Second
	// Whole response. Pages are small; this bounds slow readers holding connections open.
	writeTimeout = 30 * time.Second
	// Keep-alive connections are closed after this long idle.
	idleTimeout = 120 * time.Second
	// Go's default is 1 MiB; DRADIS's headers are a cookie and a few standard fields.
	maxHeaderBytes = 16 << 10
	// Request body cap for every route. A route that needs more (image upload, chunk 6)
	// can't raise it with its own http.MaxBytesReader, because that would only wrap the
	// already-capped body; CapBody and RejectLargeBody will need a per-route exception.
	maxBodyBytes = 1 << 20

	// httpServerErrorMessage replaces everything net/http writes to its error log.
	httpServerErrorMessage = "http server error"
)

// NewHTTPServer returns an http.Server for handler with DRADIS's timeouts and header limit.
// Its error log is routed through logger with a fixed message, because net/http's own text
// includes client addresses and panic values, which can carry request data (hard rule 4).
func NewHTTPServer(addr string, handler http.Handler, logger *slog.Logger) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		ErrorLog:          log.New(fixedMessageWriter{logger}, "", 0),
	}
}

// fixedMessageWriter logs one fixed error message per write, discarding what was written.
type fixedMessageWriter struct{ logger *slog.Logger }

func (f fixedMessageWriter) Write(p []byte) (int, error) {
	f.logger.Error(httpServerErrorMessage)
	return len(p), nil
}

// Request bodies are capped at maxBodyBytes by two middlewares:
//
//   - RejectLargeBody answers a declared Content-Length over the cap with 413 before the
//     handler runs.
//   - CapBody cuts off a body without one (chunked) with http.MaxBytesReader. Reading past the
//     cap returns *http.MaxBytesError, which handlers answer with 413.

// RejectLargeBody answers 413 to a request whose declared Content-Length is over the cap.
func RejectLargeBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > maxBodyBytes {
			http.Error(w, "Request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// CapBody makes reading past the cap fail with *http.MaxBytesError.
//
// It must be the outermost handler, given net/http's own ResponseWriter: http.MaxBytesReader
// tells net/http to close the connection when the cap is hit (otherwise net/http would try
// to read the rest of an oversized body to reuse the connection), and it can only do that
// through net/http's writer. The hook is unexported, so wrappers like the request logger
// can't pass it on.
func CapBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		next.ServeHTTP(w, r)
	})
}
