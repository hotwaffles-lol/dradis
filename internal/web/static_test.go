package web

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

func TestHashedStaticFile(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		hashed := ts.static.byName["app.css"].hashed
		if !regexp.MustCompile(`^app\.[0-9a-f]{12}\.css$`).MatchString(hashed) {
			t.Fatalf("hashed name = %q, want app.<12 hex>.css", hashed)
		}
		rec := ts.get("/static/" + hashed)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != cacheImmutable {
			t.Errorf("Cache-Control = %q, want %q", got, cacheImmutable)
		}
		if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/css") {
			t.Errorf("Content-Type = %q, want text/css", got)
		}
		if !strings.Contains(rec.Body.String(), "font-family") {
			t.Errorf("body isn't app.css: %q", rec.Body.String())
		}
	})
}

func TestPlainStaticFileRevalidates(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		rec := ts.get("/static/app.css")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != cacheRevalidate {
			t.Errorf("Cache-Control = %q, want %q", got, cacheRevalidate)
		}
		etag := rec.Header().Get("ETag")
		if !regexp.MustCompile(`^"[0-9a-f]{64}"$`).MatchString(etag) {
			t.Fatalf("ETag = %q, want a quoted SHA-256", etag)
		}

		req := httptest.NewRequestWithContext(t.Context(), "GET",
			ts.basePath+"/static/app.css", nil)
		req.Header.Set("If-None-Match", etag)
		rec = httptest.NewRecorder()
		ts.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotModified {
			t.Errorf("revalidation status = %d, want 304", rec.Code)
		}
	})
}

// A 404 must never carry a long max-age, or browsers and proxies could keep serving it after
// the file appears (a rolling deploy, say).
func TestUnknownStaticFileNotCached(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		for _, name := range []string{"app.000000000000.css", "missing.css", ""} {
			rec := ts.get("/static/" + name)
			if rec.Code != http.StatusNotFound {
				t.Errorf("%q: status = %d, want 404", name, rec.Code)
			}
			if got := rec.Header().Get("Cache-Control"); strings.Contains(got, "max-age") {
				t.Errorf("%q: 404 has Cache-Control %q", name, got)
			}
		}
	})
}

func TestLoadStatic(t *testing.T) {
	fsys := fstest.MapFS{
		"app.css":             {Data: []byte("a")},
		"icons/icon-192.png":  {Data: []byte("b")},
		"noext":               {Data: []byte("c")},
		"x.0123456789ab.css":  {Data: []byte("d")}, // looks hashed, but is a real name
		"dir/nested/deep.js":  {Data: []byte("e")},
		"dir/nested/other.js": {Data: []byte("e")}, // same content, different file
	}
	sf, err := loadStatic(fsys)
	if err != nil {
		t.Fatalf("loadStatic: %v", err)
	}
	for name, pattern := range map[string]string{
		"app.css":            `^app\.[0-9a-f]{12}\.css$`,
		"icons/icon-192.png": `^icons/icon-192\.[0-9a-f]{12}\.png$`,
		"noext":              `^noext\.[0-9a-f]{12}$`,
		"x.0123456789ab.css": `^x\.0123456789ab\.[0-9a-f]{12}\.css$`,
		"dir/nested/deep.js": `^dir/nested/deep\.[0-9a-f]{12}\.js$`,
	} {
		file, ok := sf.byName[name]
		if !ok {
			t.Errorf("%s not loaded", name)
			continue
		}
		if !regexp.MustCompile(pattern).MatchString(file.hashed) {
			t.Errorf("%s hashed as %q, want %s", name, file.hashed, pattern)
		}
		if sf.byHashed[file.hashed] != file {
			t.Errorf("%s: hashed name %q doesn't resolve back to it", name, file.hashed)
		}
	}
	if _, ok := sf.byHashed["x.0123456789ab.css"]; ok {
		t.Error("a real file name that looks hashed was treated as a hashed name")
	}
}

func TestLoadStaticRejectsUnsafeNames(t *testing.T) {
	for _, name := range []string{"a,b.css", "a b.css", "ä.css", "a%20.css", "a?.css"} {
		if _, err := loadStatic(fstest.MapFS{name: {Data: []byte("x")}}); err == nil {
			t.Errorf("%q accepted, want an error", name)
		}
	}
}

func TestLoadStaticRejectsNameClash(t *testing.T) {
	first, err := loadStatic(fstest.MapFS{"a.css": {Data: []byte("x")}})
	if err != nil {
		t.Fatalf("loadStatic: %v", err)
	}
	clash := first.byName["a.css"].hashed
	_, err = loadStatic(fstest.MapFS{
		"a.css": {Data: []byte("x")},
		clash:   {Data: []byte("y")},
	})
	if err == nil {
		t.Errorf("a real file named %q (a.css's hashed name) was accepted", clash)
	}
}

func TestAssetFunc(t *testing.T) {
	sf, err := loadStatic(fstest.MapFS{"app.css": {Data: []byte("a")}})
	if err != nil {
		t.Fatalf("loadStatic: %v", err)
	}
	for _, base := range basePaths {
		got, err := sf.assetFunc(base)("/app.css")
		want := base + "/static/" + sf.byName["app.css"].hashed
		if err != nil || got != want {
			t.Errorf("asset under %q = %q, %v; want %q", base, got, err, want)
		}
	}
	for _, bad := range []string{"/missing.css", "app.css", "/static/app.css"} {
		if got, err := sf.assetFunc("")(bad); err == nil {
			t.Errorf("asset(%q) = %q, want an error", bad, got)
		}
	}
}

// An unknown asset fails the render cleanly: a 500, and only the template name in the log.
func TestUnknownAssetGivesCleanError(t *testing.T) {
	ts := newTestServer(t, "")
	tmpl, err := ts.home.Clone()
	if err != nil {
		t.Fatalf("clone: %v", err)
	}
	if _, err := tmpl.New("content").Parse(`{{asset "/missing.css"}}`); err != nil {
		t.Fatalf("parse: %v", err)
	}
	rec := httptest.NewRecorder()
	ts.render(rec, tmpl, page{Title: "x"}, nil)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(ts.logs.String(), "missing.css") {
		t.Errorf("log quotes the template error: %s", ts.logs)
	}
}

func TestServiceWorkerScript(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		rec := ts.get("/sw.js")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		want := map[string]string{
			"Content-Type":            "text/javascript; charset=utf-8",
			"Cache-Control":           cacheRevalidate,
			"X-Content-Type-Options":  "nosniff",
			"Content-Security-Policy": contentSecurityPolicy,
			"Service-Worker-Allowed":  "",
			headerCacheOwner:          "",
			headerAssets:              "",
		}
		for name, value := range want {
			if got := rec.Header().Get(name); got != value {
				t.Errorf("%s = %q, want %q", name, got, value)
			}
		}
		if !strings.Contains(rec.Body.String(), "addEventListener('install'") {
			t.Errorf("body isn't the service worker: %q", rec.Body.String())
		}
	})
}

// The worker's URL decides its scope, so it must be at the base path, and nowhere above it.
func TestServiceWorkerOnlyAtBasePath(t *testing.T) {
	ts := newTestServer(t, "/dradis")
	for _, path := range []string{"/sw.js", "/dradis/static/sw.js"} {
		rec := httptest.NewRecorder()
		ts.handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", path, rec.Code)
		}
	}
}
