package web

import (
	"bytes"
	"context"
	"errors"
	"html/template"
	"io/fs"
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

// Pinger is the part of the store the server needs in chunk 1.
type Pinger interface {
	Ping(ctx context.Context) error
}

// page is the data every page template receives.
type page struct {
	Title string
}

// Server serves DRADIS's pages, static assets and health check.
type Server struct {
	cfg    config.Config
	db     Pinger
	logger *slog.Logger
	home   *template.Template
}

// NewServer parses the embedded templates; a template that doesn't parse stops startup.
func NewServer(cfg config.Config, db Pinger, logger *slog.Logger) (*Server, error) {
	home, err := template.New("home").
		Funcs(template.FuncMap{"path": pathFunc(cfg.BasePath)}).
		ParseFS(assets.Templates(), "layout.html", "home.html")
	if err != nil {
		return nil, err
	}
	return &Server{cfg: cfg, db: db, logger: logger, home: home}, nil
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
		{"GET " + base + "/static/", http.StripPrefix(base+"/static", staticHandler())},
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
	s.render(w, s.home, page{Title: "DRADIS"})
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
// clean 500 instead of half a page.
func (s *Server) render(w http.ResponseWriter, tmpl *template.Template, data page) {
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		// Only the template name: execution errors can quote values from the data, which may
		// be private (hard rule 4). Reproduce failures in a test to see the full error.
		s.logger.Error("render failed", "template", tmpl.Name())
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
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

// staticHandler serves the embedded static files, without directory listings.
func staticHandler() http.Handler {
	return http.FileServerFS(filesOnly{assets.Static()})
}

// filesOnly hides directories, so the file server returns 404 instead of a listing.
type filesOnly struct{ fsys fs.FS }

func (f filesOnly) Open(name string) (fs.File, error) {
	file, err := f.fsys.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	if info.IsDir() {
		return nil, errors.Join(fs.ErrNotExist, file.Close())
	}
	return file, nil
}
