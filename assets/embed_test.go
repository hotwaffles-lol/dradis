package assets

import (
	"html/template"
	"io/fs"
	"regexp"
	"testing"
)

func TestEmbeddedFiles(t *testing.T) {
	for _, tt := range []struct {
		fsys fs.FS
		name string
	}{
		{Templates(), "layout.html"},
		{Templates(), "home.html"},
		{Static(), "app.css"},
		{Static(), "app.js"},
		{Static(), "icons/icon-180.png"},
		{Static(), "icons/icon-192.png"},
		{Static(), "icons/icon-512.png"},
	} {
		data, err := fs.ReadFile(tt.fsys, tt.name)
		if err != nil {
			t.Errorf("%s not embedded: %v", tt.name, err)
			continue
		}
		if len(data) == 0 {
			t.Errorf("%s is empty", tt.name)
		}
	}
}

func TestServiceWorkerEmbedded(t *testing.T) {
	if len(ServiceWorker()) == 0 {
		t.Error("sw.js is empty")
	}
}

// Catches syntax errors and calls to functions the server doesn't provide.
func TestTemplatesParse(t *testing.T) {
	stub := func(p string) string { return p }
	funcs := template.FuncMap{"path": stub, "asset": stub}
	if _, err := template.New("").Funcs(funcs).ParseFS(Templates(), "*.html"); err != nil {
		t.Fatalf("parse templates: %v", err)
	}
}

// Under a sub-path deployment a hard-coded "/..." link would point outside DRADIS. Links
// must go through the path function instead.
var absoluteLink = regexp.MustCompile(`(?i)\b(href|src|action|formaction|poster)\s*=\s*["']?/`)

func TestTemplatesHaveNoAbsoluteLinks(t *testing.T) {
	names, err := fs.Glob(Templates(), "*.html")
	if err != nil || len(names) == 0 {
		t.Fatalf("glob templates: %v, %d files", err, len(names))
	}
	for _, name := range names {
		data, err := fs.ReadFile(Templates(), name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if loc := absoluteLink.FindIndex(data); loc != nil {
			t.Errorf("%s has a hard-coded absolute link: %q; use {{path \"/...\"}}",
				name, data[loc[0]:loc[1]])
		}
	}
}

// Static files must be linked with asset, which adds the content hash; a path link would
// load the unhashed name, which the service worker doesn't cache.
var staticPathLink = regexp.MustCompile(`\{\{-?\s*path\s+"/static/`)

func TestTemplatesLinkStaticFilesWithAsset(t *testing.T) {
	names, err := fs.Glob(Templates(), "*.html")
	if err != nil || len(names) == 0 {
		t.Fatalf("glob templates: %v, %d files", err, len(names))
	}
	for _, name := range names {
		data, err := fs.ReadFile(Templates(), name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if loc := staticPathLink.FindIndex(data); loc != nil {
			t.Errorf("%s links a static file with path: %q; use {{asset \"/...\"}}",
				name, data[loc[0]:loc[1]])
		}
	}
}
