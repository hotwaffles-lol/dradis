package web

import (
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

func TestManifest(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		rec := ts.get("/manifest.webmanifest")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		for name, want := range map[string]string{
			"Content-Type":  "application/manifest+json",
			"Cache-Control": cacheRevalidate,
		} {
			if got := rec.Header().Get(name); got != want {
				t.Errorf("%s = %q, want %q", name, got, want)
			}
		}
		if rec.Header().Get("ETag") == "" {
			t.Error("no ETag")
		}
		for _, h := range []string{headerCacheOwner, headerAssets} {
			if got := rec.Header().Get(h); got != "" {
				t.Errorf("manifest carries %s: %q", h, got)
			}
		}

		var m webManifest
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("manifest isn't JSON: %v\n%s", err, rec.Body.String())
		}
		home := ts.basePath + "/"
		if m.ID != home || m.StartURL != home || m.Scope != home {
			t.Errorf("id %q, start_url %q, scope %q; want all %q", m.ID, m.StartURL, m.Scope,
				home)
		}
		if m.Display != "standalone" || m.Name != appName {
			t.Errorf("display %q, name %q", m.Display, m.Name)
		}
		if len(m.Icons) != 2 {
			t.Fatalf("icons = %v, want 192 and 512", m.Icons)
		}
		for _, icon := range m.Icons {
			assertIcon(t, ts, icon.Src, icon.Sizes)
		}
	})
}

// assertIcon checks src is a hashed static URL serving a PNG of the stated size.
func assertIcon(t *testing.T, ts *testServer, src, sizes string) {
	t.Helper()
	hashed := regexp.MustCompile(`^` + regexp.QuoteMeta(ts.basePath) +
		`/static/icons/icon-\d+\.[0-9a-f]{12}\.png$`)
	if !hashed.MatchString(src) {
		t.Errorf("icon %q isn't a hashed static URL", src)
		return
	}
	rec := ts.get(strings.TrimPrefix(src, ts.basePath))
	if rec.Code != http.StatusOK {
		t.Errorf("%s: status %d", src, rec.Code)
		return
	}
	cfg, err := png.DecodeConfig(rec.Body)
	if err != nil {
		t.Errorf("%s isn't a PNG: %v", src, err)
		return
	}
	if got := fmt.Sprintf("%dx%d", cfg.Width, cfg.Height); got != sizes {
		t.Errorf("%s is %s, manifest says %s", src, got, sizes)
	}
}

func TestLayoutLinksHomeScreenApp(t *testing.T) {
	forEachBasePath(t, func(t *testing.T, ts *testServer) {
		body := ts.get("/").Body.String()
		for _, want := range []string{
			`<link rel="manifest" href="` + ts.basePath + `/manifest.webmanifest">`,
			`<meta name="theme-color" content="` + colorLight +
				`" media="(prefers-color-scheme: light)">`,
			`<meta name="theme-color" content="` + colorDark +
				`" media="(prefers-color-scheme: dark)">`,
			`<meta name="apple-mobile-web-app-title" content="` + appName + `">`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("page lacks %s", want)
			}
		}
		touch := regexp.MustCompile(`<link rel="apple-touch-icon" href="([^"]+)">`).
			FindStringSubmatch(body)
		if touch == nil {
			t.Fatal("page has no apple-touch-icon link")
		}
		assertIcon(t, ts, touch[1], "180x180")
	})
}
