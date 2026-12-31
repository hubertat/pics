// Package web serves the browser UI and the HTTP API of pics.
package web

import (
	"embed"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"syscall"

	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
)

//go:embed static
var static embed.FS

type server struct {
	app   *app.App
	pages pageSet
}

// Handler serves the UI and the API of a; listen is the --listen address, which decides the accepted Host values.
func Handler(a *app.App, listen string) (http.Handler, error) {
	listenHost, _, err := net.SplitHostPort(listen)
	if err != nil {
		return nil, err
	}
	pages, err := parsePages()
	if err != nil {
		return nil, err
	}
	s := &server{app: a, pages: pages}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/inventory", s.inventory)
	mux.HandleFunc("POST /api/v1/days", s.ensureDay)
	mux.HandleFunc("PUT /api/v1/files/{path...}", s.put)
	mux.HandleFunc("POST /api/v1/verify", s.verify)
	mux.HandleFunc("GET /api/v1/collections", s.read(func(r *http.Request) (any, error) {
		return a.Collections(r.Context())
	}))
	mux.HandleFunc("GET /api/v1/tags", s.read(func(r *http.Request) (any, error) { return a.Tags(r.Context()) }))
	mux.HandleFunc("GET /api/v1/days", s.read(func(r *http.Request) (any, error) {
		return a.Days(r.Context(), r.URL.Query().Get("collection"))
	}))
	mux.HandleFunc("GET /api/v1/days/{path...}", s.read(func(r *http.Request) (any, error) {
		return a.Day(r.Context(), r.PathValue("path"))
	}))
	mux.HandleFunc("GET /api/v1/captures", s.apiCaptures)
	mux.HandleFunc("PUT /api/v1/rating/{path...}", s.apiRating)
	mux.HandleFunc("POST /api/v1/tags/{path...}", s.apiEditTags)
	mux.HandleFunc("GET /api/v1/preview/{path...}", s.apiPreview)
	mux.HandleFunc("GET /{$}", s.collections)
	mux.HandleFunc("GET /collection/{path...}", s.collection)
	mux.HandleFunc("GET /day/{path...}", s.day)
	mux.HandleFunc("GET /capture/{path...}", s.capture)
	mux.HandleFunc("GET /find", s.find)
	mux.HandleFunc("GET /file/{path...}", s.file)
	mux.HandleFunc("GET /thumb/{path...}", s.thumb)
	mux.HandleFunc("POST /rating/{path...}", s.rating)
	mux.HandleFunc("POST /tags/{path...}", s.tags)
	mux.HandleFunc("GET /static/{file}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, static, "static/"+r.PathValue("file"))
	})

	cross := http.NewCrossOriginProtection()
	cross.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.failStatus(w, r, http.StatusForbidden, "cross-origin request refused")
	}))
	routes := cross.Handler(mux)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'")
		if !allowedHost(r.Host, listenHost) {
			s.failStatus(w, r, http.StatusForbidden, "this Host is not accepted; use localhost or the --listen address")
			return
		}
		routes.ServeHTTP(w, r)
	}), nil
}

// allowedHost is D27: a DNS rebinding attack needs a name, so names other than
// localhost and the listen host are refused.
func allowedHost(host, listenHost string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	} else {
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	if strings.EqualFold(host, "localhost") || listenHost != "" && strings.EqualFold(host, listenHost) {
		return true
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	listen, err := netip.ParseAddr(listenHost)
	wildcard := listenHost == "" || err == nil && listen.IsUnspecified()
	return ip.IsLoopback() || wildcard
}

// status maps an error to its HTTP status. ErrMalformed comes first: it can wrap ErrInvalid.
func status(err error) int {
	switch {
	case errors.Is(err, pics.ErrMalformed):
		return http.StatusInternalServerError
	case errors.Is(err, pics.ErrInvalid):
		return http.StatusBadRequest
	case errors.Is(err, pics.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, pics.ErrConflict):
		return http.StatusConflict
	case errors.Is(err, pics.ErrMismatch):
		return http.StatusUnprocessableEntity
	case errors.Is(err, pics.ErrLocked):
		return http.StatusServiceUnavailable
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return http.StatusInsufficientStorage
	}
	return http.StatusInternalServerError
}

func (s *server) fail(w http.ResponseWriter, r *http.Request, err error) {
	s.failStatus(w, r, status(err), err.Error())
}

// line is one entry of #message, about one capture.
type line struct{ Capture, Text string }

// captureOf names the capture of a save as day + "/" + key.
func captureOf(r *http.Request) string {
	return strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/rating/"), "/tags/")
}

// message adds a line about the capture of r to #message and leaves its controls alone.
func (s *server) message(w http.ResponseWriter, r *http.Request, code int, text string) {
	w.Header().Set("HX-Retarget", "#message")
	w.Header().Set("HX-Reswap", "beforeend")
	s.fragment(w, code, "line", line{captureOf(r), text})
}

// failStatus answers with JSON for the API, a page for a browser, and else a
// fragment that htmx puts into #message, so that a failed save never looks saved.
func (s *server) failStatus(w http.ResponseWriter, r *http.Request, code int, text string) {
	switch {
	// The client of pics asks for JSON also from /file/.
	case strings.HasPrefix(r.URL.Path, "/api/") || r.Header.Get("Accept") == "application/json":
		writeJSON(w, code, map[string]string{"error": text})
	case (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.Header.Get("HX-Request") == "":
		s.render(w, code, "error.html", errorPage{
			head: head{Title: http.StatusText(code), Crumbs: crumbs(crumb{Name: http.StatusText(code)})},
			Text: text,
		})
	default:
		s.message(w, r, code, "Not saved: "+text)
	}
}
