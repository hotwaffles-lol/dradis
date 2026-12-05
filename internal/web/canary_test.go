package web

import (
	"bytes"
	"encoding/json"
	"html/template"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hotwaffles-lol/dradis/internal/config"
	"github.com/hotwaffles-lol/dradis/internal/store"
)

// logCanary stands in for private data. It's valid in a path, query, header, cookie, method
// and host, so it can be sent everywhere a client can put data.
const logCanary = "canary-7f3a9"

// TestLogsNeverContainRequestData sends the canary in every part of a request, to every
// route and to the error paths, and fails if it shows up anywhere in the logs, at any level.
// Hard rule 4: private data is never logged.
func TestLogsNeverContainRequestData(t *testing.T) {
	for _, basePath := range basePaths {
		t.Run("base="+basePath, func(t *testing.T) {
			var logs bytes.Buffer
			srv, db := newCanaryServer(t, basePath, &logs)
			handler := srv.Handler()

			send := func(method, path string, body []byte, edit func(*http.Request)) {
				req := httptest.NewRequestWithContext(t.Context(),
					method, path, bytes.NewReader(body))
				addCanaryHeaders(req)
				if edit != nil {
					edit(req)
				}
				handler.ServeHTTP(httptest.NewRecorder(), req)
			}
			b := basePath
			for _, path := range []string{
				b + "/?q=" + logCanary,
				b + "/static/app.css?" + logCanary,
				b + "/static/" + srv.static.byName["app.css"].hashed + "?" + logCanary,
				b + "/static/app." + logCanary + ".css",
				b + "/static/" + logCanary + ".css",
				b + "/static/",
				b + "/healthz?q=" + logCanary,
				b + "/sw.js?" + logCanary,
				b + "/manifest.webmanifest?" + logCanary,
				b + "/" + logCanary,
				"/" + logCanary + "/",
			} {
				send("GET", path, nil, nil)
			}
			if b != "" {
				send("GET", b+"?q="+logCanary, nil, nil) // redirect to b+"/"
			}
			send(logCanary, b+"/", nil, nil)            // unknown method
			send("POST", b+"/", []byte(logCanary), nil) // 405
			send("POST", b+"/", bytes.Repeat([]byte(logCanary), maxBodyBytes/len(logCanary)+1),
				nil) // 413
			send("GET", b+"/", nil, func(r *http.Request) { r.Host = logCanary + ".example" })

			// Error paths inside handlers. Today's template errors don't quote data, so the render
			// call can't leak the canary here; TestBrokenTemplateGivesCleanError checks that
			// the error text itself is never logged.
			broken := template.Must(template.New("layout").Parse(`{{.Title}}{{.NoSuchField}}`))
			srv.render(httptest.NewRecorder(), broken, page{Title: logCanary}, nil)
			NewHTTPServer("127.0.0.1:0", handler, srv.logger).ErrorLog.Printf(
				"http: panic serving 203.0.113.5:4000: %s", logCanary)
			panicking := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				panic(logCanary + r.URL.String())
			})
			req := httptest.NewRequestWithContext(t.Context(), "GET", b+"/?q="+logCanary, nil)
			addCanaryHeaders(req)
			Recover(srv.logger, panicking).ServeHTTP(httptest.NewRecorder(), req)
			if err := db.Close(); err != nil {
				t.Fatalf("close: %v", err)
			}
			send("GET", b+"/healthz?q="+logCanary, nil, nil) // 503

			if strings.Contains(logs.String(), logCanary) {
				t.Fatalf("logs contain request data:\n%s", logs.String())
			}
			assertEveryRouteLogged(t, srv, &logs)
		})
	}
}

// newCanaryServer logs at Debug level, so nothing escapes the check by being below Info.
func newCanaryServer(t *testing.T, basePath string, logs *bytes.Buffer) (*Server, *store.Store) {
	t.Helper()
	cfg, err := config.Load(func(key string) (string, bool) {
		if key == "DRADIS_BASE_URL" {
			return "http://example.com" + basePath, true
		}
		return "", false
	})
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	srv, err := NewServer(cfg, db, logger)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return srv, db
}

func addCanaryHeaders(r *http.Request) {
	for _, name := range []string{
		"Authorization", "User-Agent", "Referer", "Origin", "Accept-Language",
		"X-Forwarded-For", "X-Requested-With", "X-" + logCanary,
	} {
		r.Header.Set(name, logCanary)
	}
	r.AddCookie(&http.Cookie{Name: "session", Value: logCanary})
	r.AddCookie(&http.Cookie{Name: logCanary, Value: "x"})
}

// assertEveryRouteLogged keeps the test honest as routes are added: each registered route
// must have been hit above.
func assertEveryRouteLogged(t *testing.T, srv *Server, logs *bytes.Buffer) {
	t.Helper()
	logged := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var entry struct{ Route string }
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line is not JSON: %q", line)
		}
		logged[entry.Route] = true
	}
	for _, rt := range srv.routes() {
		if !logged[rt.pattern] {
			t.Errorf("route %q was never exercised; add a request for it above", rt.pattern)
		}
	}
}
