package web

import (
	"bytes"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hotwaffles-lol/dradis/internal/config"
	"github.com/hotwaffles-lol/dradis/internal/logging"
	"github.com/hotwaffles-lol/dradis/internal/store"
)

// basePaths covers both deployment shapes: own (sub)domain, and a sub-path of a shared host.
var basePaths = []string{"", "/dradis"}

type testServer struct {
	*Server
	t        *testing.T
	db       *store.Store
	logs     *bytes.Buffer
	basePath string
	handler  http.Handler
}

func newTestServer(t *testing.T, basePath string) *testServer {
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

	var logs bytes.Buffer
	srv, err := NewServer(cfg, db, logging.New(&logs))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return &testServer{
		Server: srv, t: t, db: db, logs: &logs, basePath: basePath, handler: srv.Handler(),
	}
}

// get requests basePath+path; httptest's default Host (example.com) matches the base URL.
func (ts *testServer) get(path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	ts.handler.ServeHTTP(rec, httptest.NewRequestWithContext(ts.t.Context(), "GET",
		ts.basePath+path, nil))
	return rec
}

func forEachBasePath(t *testing.T, test func(t *testing.T, ts *testServer)) {
	for _, basePath := range basePaths {
		t.Run("base="+basePath, func(t *testing.T) {
			test(t, newTestServer(t, basePath))
		})
	}
}

func TestHomePage(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		rec := ts.get("/")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "DRADIS") {
			t.Errorf("body doesn't contain DRADIS: %s", body)
		}
		if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Errorf("Content-Type = %q", got)
		}
		if rec.Header().Get("Content-Security-Policy") == "" {
			t.Error("CSP header missing")
		}
		link := regexp.MustCompile(`href="` + regexp.QuoteMeta(ts.basePath) +
			`/static/app\.[0-9a-f]{12}\.css"`)
		if !link.MatchString(body) {
			t.Errorf("body doesn't link the hashed stylesheet (%s): %s", link, body)
		}
	})
}

func TestHomePageLogsRoutePattern(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		ts.get("/")
		want := `"route":"GET ` + ts.basePath + `/{$}"`
		if !strings.Contains(ts.logs.String(), want) {
			t.Errorf("logs = %s, want %s", ts.logs, want)
		}
	})
}

func TestWrongHostRejectedWithHeaders(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		req := httptest.NewRequestWithContext(t.Context(), "GET", ts.basePath+"/", nil)
		req.Host = "evil.example"
		rec := httptest.NewRecorder()
		ts.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusMisdirectedRequest {
			t.Errorf("status = %d, want 421", rec.Code)
		}
		if rec.Header().Get("Content-Security-Policy") == "" {
			t.Error("CSP header missing on 421")
		}
	})
}

func TestTemplateValuesAreEscaped(t *testing.T) {
	ts := newTestServer(t, "")
	rec := httptest.NewRecorder()
	ts.render(rec, ts.home, page{Title: "<script>alert(1)</script>"}, nil)
	body := rec.Body.String()
	if strings.Contains(body, "<script>") {
		t.Fatalf("unescaped value in page: %s", body)
	}
	if !strings.Contains(body, "&lt;script&gt;") {
		t.Errorf("escaped value missing from page: %s", body)
	}
}

func TestBrokenTemplateGivesCleanError(t *testing.T) {
	ts := newTestServer(t, "")
	// Writes some output, then fails on the missing field.
	broken := template.Must(template.New("layout").Parse(
		`<p>partial output</p>{{.NoSuchField}}`))
	rec := httptest.NewRecorder()
	ts.render(rec, broken, page{Title: "x"}, nil)

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "partial output") {
		t.Errorf("partial page sent: %s", rec.Body.String())
	}
	if !strings.Contains(ts.logs.String(), `"level":"ERROR"`) {
		t.Errorf("render failure not logged: %s", ts.logs)
	}
	// Template errors can quote data; the log must not.
	if strings.Contains(ts.logs.String(), "NoSuchField") {
		t.Errorf("log includes the template error text: %s", ts.logs)
	}
}

// render logs the template's name on failure, so every page template needs one.
func TestPageTemplatesAreNamed(t *testing.T) {
	ts := newTestServer(t, "")
	if ts.home.Name() == "" {
		t.Error("home template has no name; render failures would log an empty one")
	}
}

func TestPathFunc(t *testing.T) {
	for _, tt := range []struct{ basePath, in, want string }{
		{"", "/static/app.css", "/static/app.css"},
		{"/dradis", "/static/app.css", "/dradis/static/app.css"},
		{"/dradis", "/", "/dradis/"},
	} {
		got, err := pathFunc(tt.basePath)(tt.in)
		if err != nil || got != tt.want {
			t.Errorf("path(%q) under %q = %q, %v; want %q", tt.in, tt.basePath, got, err, tt.want)
		}
	}
	// Without a leading slash the base path would be glued onto the name ("/dradisstatic").
	if _, err := pathFunc("/dradis")("static/app.css"); err == nil {
		t.Error("path accepted a relative path, want error")
	}
}

func TestStaticFiles(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		rec := ts.get("/static/app.css")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/css") {
			t.Errorf("Content-Type = %q, want text/css", got)
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Error("nosniff missing on static file")
		}
	})
}

func TestStaticHasNoDirectoryListing(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		for _, path := range []string{"/static/", "/static/missing.css"} {
			rec := ts.get(path)
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s: status = %d, want 404", path, rec.Code)
			}
			if strings.Contains(rec.Body.String(), "app.css") {
				t.Errorf("%s: response lists files: %s", path, rec.Body.String())
			}
		}
	})
}

// The router cleans ".." out of paths (redirecting to the cleaned path) before any handler
// runs, and the embedded FS has nothing outside static/ to reach anyway.
func TestStaticPathTraversal(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		for _, path := range []string{"/static/../go.mod", "/static/%2e%2e/go.mod",
			"/static/..%2fgo.mod", "/static/../templates/home.html"} {
			rec := ts.get(path)
			if rec.Code == http.StatusOK {
				t.Errorf("%s: status 200, want a redirect or 404: %s", path, rec.Body.String())
			}
		}
	})
}

func TestHealthz(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		if rec := ts.get("/healthz"); rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if err := ts.db.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}
		if rec := ts.get("/healthz"); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("status with database closed = %d, want 503", rec.Code)
		}
	})
}

func TestBasePathRouting(t *testing.T) {
	ts := newTestServer(t, "/dradis")

	rec := httptest.NewRecorder()
	ts.handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", "/dradis", nil))
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/dradis/" {
		t.Errorf("/dradis: status %d, Location %q; want 301 to /dradis/",
			rec.Code, rec.Header().Get("Location"))
	}

	for _, path := range []string{"/", "/static/app.css", "/healthz", "/dradisx/", "/other/"} {
		rec := httptest.NewRecorder()
		ts.handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s outside the base path: status = %d, want 404", path, rec.Code)
		}
	}
}

func TestUnknownPathIs404(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		if rec := ts.get("/nope"); rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404", rec.Code)
		}
	})
}

func TestHomeRejectsPost(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(),
			"POST", ts.basePath+"/", strings.NewReader("x"))
		ts.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("status = %d, want 405", rec.Code)
		}
	})
}

// The body limit is wired into the handler, ahead of routing.
func TestOversizeBodyRejected(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		req := httptest.NewRequestWithContext(t.Context(),
			"POST", ts.basePath+"/", strings.NewReader("x"))
		req.ContentLength = maxBodyBytes + 1
		rec := httptest.NewRecorder()
		ts.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("status = %d, want 413", rec.Code)
		}
	})
}

// A panicking route goes through the full middleware stack: the client gets a clean 500 with
// the security headers and none of the headers the handler set, and the request log records
// the 500 against the route.
func TestPanicGivesLoggedServerError(t *testing.T) {
	ts := newTestServer(t, "")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /boom", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "half", Value: "built"})
		panic("boom")
	})
	rec := httptest.NewRecorder()
	ts.middleware(mux).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(),
		"GET", "/boom", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Error("CSP missing on recovered 500")
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Errorf("Set-Cookie from the panicking handler was sent: %q", got)
	}
	logs := ts.logs.String()
	for _, want := range []string{
		`"msg":"handler panicked","route":"GET /boom"`,
		`"msg":"request","method":"GET","route":"GET /boom","status":500`,
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs missing %s:\n%s", want, logs)
		}
	}
}

// Once a chunked body passes the cap, net/http must be told to close the connection, or it
// tries to drain the rest of the oversized body to reuse it. That only works if the body
// reader is given net/http's own ResponseWriter, so it has to sit outside every middleware
// that wraps the writer. A real server is needed: httptest.ResponseRecorder has no
// connection.
func TestOversizeChunkedBodyClosesConnection(t *testing.T) {
	ts := newTestServer(t, "")
	mux := http.NewServeMux()
	mux.Handle("POST /upload", readAll)
	server := httptest.NewServer(ts.middleware(mux))
	defer server.Close()

	// io.MultiReader hides the length, so the client sends the body chunked.
	body := io.MultiReader(bytes.NewReader(make([]byte, maxBodyBytes+1)))
	req, err := http.NewRequestWithContext(t.Context(), "POST", server.URL+"/upload", body)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Host = "example.com"
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", resp.StatusCode)
	}
	if !resp.Close {
		t.Error("response doesn't close the connection (no Connection: close)")
	}
}

func TestHomePageCacheHeaders(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		rec := ts.get("/")
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", got)
		}
		if got := rec.Header().Get(headerCacheOwner); got != fixedCacheOwner {
			t.Errorf("%s = %q, want %q", headerCacheOwner, got, fixedCacheOwner)
		}
		urls := strings.Split(rec.Header().Get(headerAssets), ", ")
		if len(urls) != len(ts.static.byName) {
			t.Fatalf("%s lists %d URLs, want one per static file (%d): %q",
				headerAssets, len(urls), len(ts.static.byName), urls)
		}
		for _, u := range urls {
			path, ok := strings.CutPrefix(u, ts.basePath+"/static/")
			if !ok {
				t.Errorf("asset URL %q isn't under %s/static/", u, ts.basePath)
				continue
			}
			got := ts.get("/static/" + path)
			if got.Code != http.StatusOK || got.Header().Get("Cache-Control") != cacheImmutable {
				t.Errorf("%s: status %d, Cache-Control %q; want 200, immutable",
					u, got.Code, got.Header().Get("Cache-Control"))
			}
		}
	})
}

// Only a successfully rendered page may be cached by the service worker: no other response,
// and no error, carries its headers.
func TestCacheHeadersOnlyOnPage(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		responses := map[string]*httptest.ResponseRecorder{
			"404":     ts.get("/nope"),
			"healthz": ts.get("/healthz"),
			"static":  ts.get("/static/app.css"),
		}
		req := httptest.NewRequestWithContext(t.Context(), "GET", ts.basePath+"/", nil)
		req.Host = "evil.example"
		responses["421"] = httptest.NewRecorder()
		ts.handler.ServeHTTP(responses["421"], req)

		if ts.basePath != "" {
			rec := httptest.NewRecorder()
			ts.handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET",
				ts.basePath, nil))
			responses["base redirect"] = rec
		}

		broken := template.Must(template.New("layout").Parse(`{{.NoSuchField}}`))
		responses["render 500"] = httptest.NewRecorder()
		ts.render(responses["render 500"], broken, page{Title: "x"}, ts.pageCacheHeaders)

		mux := http.NewServeMux()
		mux.HandleFunc("GET /boom", func(w http.ResponseWriter, r *http.Request) {
			ts.pageCacheHeaders(w.Header())
			panic("boom")
		})
		responses["panic 500"] = httptest.NewRecorder()
		ts.middleware(mux).ServeHTTP(responses["panic 500"],
			httptest.NewRequestWithContext(t.Context(), "GET", "/boom", nil))

		for name, rec := range responses {
			for _, h := range []string{headerCacheOwner, headerAssets} {
				if got := rec.Header().Get(h); got != "" {
					t.Errorf("%s (status %d) has %s: %q", name, rec.Code, h, got)
				}
			}
		}
	})
}

// app.js must come before any other script: it creates the only Trusted Types policy the
// CSP allows.
func TestHomePageLoadsAppScriptFirst(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		body := ts.get("/").Body.String()
		first := regexp.MustCompile(`<script[^>]*>`).FindString(body)
		want := regexp.MustCompile(`^<script type="module" src="` +
			regexp.QuoteMeta(ts.basePath) + `/static/app\.[0-9a-f]{12}\.js">$`)
		if !want.MatchString(first) {
			t.Errorf("first script tag = %q, want app.js as a module (%s)", first, want)
		}
	})
}
