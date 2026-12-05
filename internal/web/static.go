package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

// hashLen is how many hex characters of a file's SHA-256 go into its hashed name: 48 bits,
// ample to tell a handful of versions of one file apart, and short enough to read in URLs.
const hashLen = 12

// Cache lifetimes for static files. A hashed name always refers to the same bytes, so
// browsers may keep it for a year (the longest max-age caches honour) without asking again.
// A plain name can change with any deploy, so browsers must revalidate it every time; the
// ETag makes that a cheap 304.
const (
	cacheImmutable  = "public, max-age=31536000, immutable"
	cacheRevalidate = "no-cache"
	// cacheNever is for pages: see pageCacheHeaders.
	cacheNever = "no-store"
)

// staticName limits static file names to URL-safe characters, so their URLs never need
// escaping and the comma-separated asset list (Dradis-Assets) can't be split wrongly.
var staticName = regexp.MustCompile(`^[A-Za-z0-9._~-]+(/[A-Za-z0-9._~-]+)*$`)

// staticFile is one embedded static file, under its logical name ("app.css") and its
// content-hashed name ("app.3f9a1c2e7b40.css").
type staticFile struct {
	name    string
	hashed  string
	etag    string
	content []byte
}

// staticFiles serves the embedded static files under both names. Hashed names are resolved
// only by exact lookup, never by taking a hash out of a path, so only names built here can
// be served as immutable.
type staticFiles struct {
	byName   map[string]*staticFile
	byHashed map[string]*staticFile
}

// loadStatic reads and hashes every file in fsys, including subdirectories.
func loadStatic(fsys fs.FS) (*staticFiles, error) {
	sf := &staticFiles{
		byName:   map[string]*staticFile{},
		byHashed: map[string]*staticFile{},
	}
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !staticName.MatchString(name) {
			return fmt.Errorf("static file %q: name must use only letters, digits and . _ ~ -",
				name)
		}
		content, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		file := newStaticFile(name, content)
		sf.byName[name] = file
		sf.byHashed[file.hashed] = file
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("load static files: %w", err)
	}
	// A real file named like another file's hashed name would make its URL ambiguous.
	for hashed := range sf.byHashed {
		if _, ok := sf.byName[hashed]; ok {
			return nil, fmt.Errorf("static file %q clashes with a hashed name", hashed)
		}
	}
	return sf, nil
}

func newStaticFile(name string, content []byte) *staticFile {
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	return &staticFile{
		name:    name,
		hashed:  hashedName(name, digest[:hashLen]),
		etag:    `"` + digest + `"`,
		content: content,
	}
}

// hashedName puts hash before the extension: "icons/x.png" -> "icons/x.<hash>.png".
func hashedName(name, hash string) string {
	ext := path.Ext(path.Base(name))
	return strings.TrimSuffix(name, ext) + "." + hash + ext
}

// url returns the hashed URL of the file with logical name, under basePath.
func (sf *staticFiles) url(basePath, name string) (string, error) {
	file, ok := sf.byName[name]
	if !ok {
		return "", fmt.Errorf("no static file %q", name)
	}
	return basePath + "/static/" + file.hashed, nil
}

// urls returns the hashed URL of every file under basePath, sorted.
func (sf *staticFiles) urls(basePath string) []string {
	urls := make([]string, 0, len(sf.byHashed))
	for hashed := range sf.byHashed {
		urls = append(urls, basePath+"/static/"+hashed)
	}
	slices.Sort(urls)
	return urls
}

// assetFunc returns the "asset" template function: the hashed URL of a static file, given
// as a root-relative logical name ({{asset "/app.css"}}). An unknown name fails the render,
// so a typo can't ship.
func (sf *staticFiles) assetFunc(basePath string) func(string) (string, error) {
	return func(name string) (string, error) {
		logical, ok := strings.CutPrefix(name, "/")
		if !ok {
			return "", errors.New("asset: argument must start with /")
		}
		return sf.url(basePath, logical)
	}
}

// ServeHTTP serves the file named by the route's {file} wildcard. Cache-Control is set only
// once the name has resolved, so a 404 is never cached as immutable.
func (sf *staticFiles) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	cacheControl := cacheImmutable
	file, ok := sf.byHashed[name]
	if !ok {
		cacheControl = cacheRevalidate
		file, ok = sf.byName[name]
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	file.serve(w, r, cacheControl)
}

// serve sends the file with cacheControl and its ETag. Embedded files have no modification
// time; the ETag does the revalidating.
func (f *staticFile) serve(w http.ResponseWriter, r *http.Request, cacheControl string) {
	w.Header().Set("Cache-Control", cacheControl)
	w.Header().Set("ETag", f.etag)
	http.ServeContent(w, r, f.name, time.Time{}, bytes.NewReader(f.content))
}

// fileHandler serves a file that must keep a fixed URL, revalidated on every use (no-cache;
// the ETag makes an unchanged file a 304):
//   - the service worker, from the base path so its scope is the base path. Browsers check
//     it for updates on every navigation. Never send Service-Worker-Allowed, which would let
//     the worker claim a wider scope.
//   - the web app manifest.
func fileHandler(file *staticFile, contentType string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		file.serve(w, r, cacheRevalidate)
	})
}
