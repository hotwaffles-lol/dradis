package web

import (
	"bytes"
	"context"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/hotwaffles-lol/dradis/assets"
	"github.com/hotwaffles-lol/dradis/internal/config"
	"github.com/hotwaffles-lol/dradis/internal/logging"
)

// healthTimeout bounds the database ping in /healthz, so a wedged database fails the check
// instead of hanging it. Container health checks typically time out at 30 s; 2 s is well
// inside that.
const healthTimeout = 2 * time.Second

// Headers the service worker reads on a page it may cache (docs/design.md, "Page load").
// assets/sw.js uses the same names.
const (
	// headerCacheOwner says whose page this is, as an opaque tag the worker only compares.
	headerCacheOwner = "Dradis-Cache-Owner"
	// headerAssets lists every hashed static URL, comma-separated, so the worker can store a
	// page together with everything it needs.
	headerAssets = "Dradis-Assets"
)

// fixedCacheOwner tags every cached page until chunk 3 brings users; then the tag becomes a
// per-user value that doesn't reveal the user ID, set in pageCacheHeaders.
const fixedCacheOwner = "owner"

// Pinger is the part of the store the server needs in chunk 1.
type Pinger interface {
	Ping(ctx context.Context) error
}

// page is the data every page template receives. Use newPage, which fills in the fields
// every page shares.
type page struct {
	Title string
	// ThemeLight and ThemeDark are the browser UI colours for each colour scheme.
	ThemeLight, ThemeDark string
}

func newPage(title string) page {
	return page{Title: title, ThemeLight: colorLight, ThemeDark: colorDark}
}

// Server serves DRADIS's pages, static assets and health check.
type Server struct {
	cfg      config.Config
	db       Pinger
	logger   *slog.Logger
	home     *template.Template
	static   *staticFiles
	worker   *staticFile
	manifest *staticFile
	// assetList is the Dradis-Assets value, built once: the files can't change while running.
	assetList string
}

// NewServer hashes the embedded static files and parses the embedded templates; a static
// file with a bad name or a template that doesn't parse stops startup.
func NewServer(cfg config.Config, db Pinger, logger *slog.Logger) (*Server, error) {
	static, err := loadStatic(assets.Static())
	if err != nil {
		return nil, err
	}
	home, err := template.New("home").
		Funcs(template.FuncMap{
			"path":  pathFunc(cfg.BasePath),
			"asset": static.assetFunc(cfg.BasePath),
		}).
		ParseFS(assets.Templates(), "layout.html", "home.html")
	if err != nil {
		return nil, err
	}
	manifest, err := buildManifest(cfg.BasePath, static)
	if err != nil {
		return nil, err
	}
	return &Server{
		cfg: cfg, db: db, logger: logger, home: home, static: static,
		worker:    newStaticFile("sw.js", assets.ServiceWorker()),
		manifest:  newStaticFile("manifest.webmanifest", manifest),
		assetList: strings.Join(static.urls(cfg.BasePath), ", "),
	}, nil
}

// Handler returns the complete handler: the routes wrapped in the middleware.
//
// Routes are registered with the base path in each pattern rather than behind
// http.StripPrefix, which would hide the matched pattern from the request log. Anything
// outside the base path matches no route and gets 404.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	for _, rt := range s.routes() {
		mux.Handle(rt.pattern, rt.handler)
	}
	return s.middleware(mux)
}

// middleware wraps routes in every middleware. Order, outermost first:
//
//   - body cap: must receive net/http's own ResponseWriter (see CapBody).
//   - request log: sees every response, including rejections and recovered panics below it.
//   - panic recovery: turns a panic into a 500 the request log can record.
//   - security headers: set before anything can respond, so 421s get them too.
//   - Host check.
//   - declared body size check (RejectLargeBody).
//   - routes.
//
// routes must be the http.ServeMux itself, so the request log sees the matched pattern.
func (s *Server) middleware(routes http.Handler) http.Handler {
	h := routes
	h = RejectLargeBody(h)
	h = HostCheck(s.cfg.BaseURL, h)
	h = SecurityHeaders(h)
	h = Recover(s.logger, h)
	h = logging.Requests(s.logger, h)
	return CapBody(h)
}

type route struct {
	pattern string
	handler http.Handler
}

// routes lists every route, with the base path in each pattern. It's a list rather than
// direct mux calls so tests can check every route (the log canary test does).
func (s *Server) routes() []route {
	base := s.cfg.BasePath
	routes := []route{
		{"GET " + base + "/{$}", http.HandlerFunc(s.handleHome)},
		{"GET " + base + "/static/{file...}", s.static},
		{"GET " + base + "/sw.js", fileHandler(s.worker, "text/javascript; charset=utf-8")},
		{"GET " + base + "/manifest.webmanifest",
			fileHandler(s.manifest, "application/manifest+json")},
		{"GET " + base + "/healthz", http.HandlerFunc(s.handleHealthz)},
	}
	if base != "" {
		// Without this, /dradis would 404: the home pattern is /dradis/ exactly.
		routes = append(routes, route{"GET " + base,
			http.RedirectHandler(base+"/", http.StatusMovedPermanently)})
	}
	return routes
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	s.render(w, s.home, newPage(appName), s.pageCacheHeaders)
}

// pageCacheHeaders marks a page the service worker may cache. It's the one place that decides
// the cache owner, so chunk 3 changes only this.
//
// no-store keeps the page out of the browser's HTTP cache, so the worker's cache is the only
// stored copy and its owner checks and wipes reach all of it. (The worker's Cache Storage
// ignores no-store.) no-cache would gain nothing: the page has no validators to revalidate.
func (s *Server) pageCacheHeaders(h http.Header) {
	h.Set("Cache-Control", "no-store")
	h.Set(headerCacheOwner, fixedCacheOwner)
	h.Set(headerAssets, s.assetList)
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), healthTimeout)
	defer cancel()
	if err := s.db.Ping(ctx); err != nil {
		s.logger.Error("health check: database unavailable", "error", err)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if _, err := w.Write([]byte("ok\n")); err != nil {
		// The client went away mid-response; nothing more to send.
		s.logger.Debug("write health check", "error", err)
	}
}

// render executes tmpl's "layout" into a buffer first, so a failure part-way through sends a
// clean 500 instead of half a page. setHeaders, if not nil, adds headers to a successful
// response only, so an error never carries them.
func (s *Server) render(w http.ResponseWriter, tmpl *template.Template, data page,
	setHeaders func(http.Header)) {
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		// Only the template name: execution errors can quote values from the data, which may
		// be private (hard rule 4). Reproduce failures in a test to see the full error.
		s.logger.Error("render failed", "template", tmpl.Name())
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	if setHeaders != nil {
		setHeaders(w.Header())
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if _, err := buf.WriteTo(w); err != nil {
		// The client went away mid-response; nothing more to send.
		s.logger.Debug("write page", "error", err)
	}
}

// pathFunc returns the "path" template function: it prepends basePath to a root-relative
// path, so links work under a sub-path deployment.
func pathFunc(basePath string) func(string) (string, error) {
	return func(p string) (string, error) {
		if !strings.HasPrefix(p, "/") {
			return "", errors.New("path: argument must start with /")
		}
		return basePath + p, nil
	}
}
