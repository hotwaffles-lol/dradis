// Package assets embeds DRADIS's HTML templates and static assets into the binary, so a
// deployment is one file and nothing is loaded from anywhere else (hard rule 1).
//
// Templates are rendered by internal/web, which provides these template functions:
//
//	path  prepends the base path to a root-relative path: {{path "/static/app.css"}}.
//	      Every link must use it, so DRADIS works under a sub-path (/dradis/...).
//
// In CSS, write url() values relative to the stylesheet (url(icons/x.svg)), never starting
// with "/", for the same reason. internal/policy enforces both.
//
// Templates must never output HTML taken from data; see docs/design.md, "Hard rules".
package assets

import (
	"embed"
	"io/fs"
)

//go:embed templates static
var files embed.FS

// Templates returns the *.html templates, at the root of the FS.
func Templates() fs.FS { return mustSub("templates") }

// Static returns the files served under /static/, at the root of the FS.
func Static() fs.FS { return mustSub("static") }

// mustSub panics only if dir isn't a valid path, which the embed directive above rules out.
func mustSub(dir string) fs.FS {
	sub, err := fs.Sub(files, dir)
	if err != nil {
		panic(err)
	}
	return sub
}
