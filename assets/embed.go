// Package assets embeds DRADIS's HTML templates and static assets into the binary, so a
// deployment is one file and nothing is loaded from anywhere else (hard rule 1).
//
// Templates are rendered by internal/web, which provides these template functions:
//
//	asset  the URL of a static file under its content-hashed name, with the base path:
//	       {{asset "/app.css"}} gives /dradis/static/app.3f9a1c2e7b40.css. Every link to a
//	       static file must use it: the hashed name can be cached for a year, and it is the
//	       name the service worker caches offline. An unknown file fails the render.
//	path   prepends the base path to any other root-relative path: {{path "/healthz"}}.
//	       Every other link must use it, so DRADIS works under a sub-path (/dradis/...).
//
// CSS can't use url() or @import yet: a referenced file can only be named without its hash,
// so the service worker wouldn't cache it. assets tests and internal/policy enforce these
// rules.
//
// The home-screen icons in static/icons/ are drawn in code (icons_test.go), which fails if
// the committed files differ; regenerate them with go test ./assets -run TestIcons
// -update-icons.
//
// Templates must never output HTML taken from data; see docs/design.md, "Hard rules".
package assets

import (
	"embed"
	"io/fs"
)

//go:embed templates static sw.js
var files embed.FS

// Templates returns the *.html templates, at the root of the FS.
func Templates() fs.FS { return mustSub("templates") }

// Static returns the files served under /static/, at the root of the FS.
func Static() fs.FS { return mustSub("static") }

// ServiceWorker returns the service worker script. It isn't under static/: a worker controls
// only paths below its own URL, so internal/web serves it from the base path.
func ServiceWorker() []byte {
	data, err := fs.ReadFile(files, serviceWorkerFile)
	if err != nil {
		panic(err) // unreachable: the embed directive above includes the file
	}
	return data
}

// serviceWorkerFile is named in the embed directive above too; keep them in step.
const serviceWorkerFile = "sw.js"

// mustSub panics only if dir isn't a valid path, which the embed directive above rules out.
func mustSub(dir string) fs.FS {
	sub, err := fs.Sub(files, dir)
	if err != nil {
		panic(err)
	}
	return sub
}
