// Package web serves DRADIS's pages and assets, and holds the HTTP middleware every request
// passes through.
package web

import (
	"net/http"
	"net/url"

	"github.com/hotwaffles-lol/dradis/internal/config"
)

// HostCheck rejects requests whose Host header isn't baseURL's host, with 421 Misdirected
// Request. This blocks DNS rebinding, where a hostile site points its own domain at the
// server's address (127.0.0.1, a tailnet IP) and reads responses as same-origin.
//
// There are no exemptions, including for health checks: they must send the right Host.
// baseURL must already be normalised by config.Load.
func HostCheck(baseURL *url.URL, next http.Handler) http.Handler {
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
	contentSecurityPolicy = "default-src 'self'; base-uri 'none'; form-action 'self'; " +
		"frame-ancestors 'none'; object-src 'none'"
	// Deny powerful features DRADIS doesn't use. Passkeys (publickey-credentials-*) are left
	// at their default, which allows DRADIS's own origin.
	permissionsPolicy = "accelerometer=(), camera=(), geolocation=(), gyroscope=(), " +
		"magnetometer=(), microphone=(), payment=(), usb=()"
)

// SecurityHeaders sets DRADIS's security headers on every response, before the handler runs,
// so error responses get them too.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		// Don't tell other sites which DRADIS page a link was clicked from.
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Permissions-Policy", permissionsPolicy)
		next.ServeHTTP(w, r)
	})
}
