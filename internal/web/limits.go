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
	// Default request body cap. Routes that need more (image upload, chunk 6) raise it
	// explicitly with their own http.MaxBytesReader.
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

// LimitBody caps request bodies at maxBodyBytes. A declared Content-Length over the cap gets
// 413 before the handler runs; a body without one (chunked) is cut off by
// http.MaxBytesReader, and reading past the cap returns *http.MaxBytesError, which handlers
// answer with 413.
func LimitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > maxBodyBytes {
			http.Error(w, "Request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		next.ServeHTTP(w, r)
	})
}
