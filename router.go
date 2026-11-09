package interlocutor

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"

	"github.com/aifimmunology/go-interlocutor/internal/schema"
)

// Middleware wraps an http.Handler. It is the standard net/http shape, so
// otelhttp, gorilla/handlers, chi/middleware etc. all work unchanged.
type Middleware = func(http.Handler) http.Handler

// Mountable is anything that can register routes on a Router. Resource is the
// main implementation.
type Mountable interface {
	Mount(*Router)
}

// Router is an http.Handler that serves mounted Resources plus built-in
// /ping and /openapi.json routes. It is a thin layer over http.ServeMux.
type Router struct {
	mux  *http.ServeMux
	mw   []Middleware
	log  *slog.Logger
	spec *schema.Spec

	noBuiltins bool

	once    sync.Once
	handler http.Handler
}

// RouterOption configures NewRouter.
type RouterOption func(*Router)

// WithLogger sets the logger (default slog.Default()).
func WithLogger(l *slog.Logger) RouterOption { return func(r *Router) { r.log = l } }

// WithAPIInfo sets the title and version in the generated OpenAPI document.
func WithAPIInfo(title, version string) RouterOption {
	return func(r *Router) { r.spec.Title, r.spec.Version = title, version }
}

// WithoutBuiltins omits the /ping and /openapi.json routes. Use it when
// embedding a Router in a larger service that owns those paths (the document
// is still available from OpenAPI).
func WithoutBuiltins() RouterOption { return func(r *Router) { r.noBuiltins = true } }

// NewRouter creates a Router.
func NewRouter(opts ...RouterOption) *Router {
	rt := &Router{
		mux:  http.NewServeMux(),
		log:  slog.Default(),
		spec: schema.NewSpec("API", "0.0.0"),
	}
	for _, o := range opts {
		o(rt)
	}
	if rt.noBuiltins {
		return rt
	}
	rt.mux.HandleFunc("GET /ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": 200, "message": "OK"})
	})
	rt.mux.HandleFunc("GET /openapi.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(rt.spec.JSON())
	})
	return rt
}

// OpenAPI returns the generated OpenAPI 3 document for the mounted resources.
func (rt *Router) OpenAPI() []byte { return rt.spec.JSON() }

// Matches reports whether a registered route handles r's method and path. It
// lets interlocutor be embedded in another router, one resource at a time:
//
//	legacy.MatcherFunc(func(r *http.Request, _ *mux.RouteMatch) bool { return pr.Matches(r) }).Handler(pr)
func (rt *Router) Matches(r *http.Request) bool {
	_, pattern := rt.mux.Handler(r)
	return pattern != ""
}

// Use adds router-wide middleware. The first one added is outermost. It must
// be called before the router starts serving.
func (rt *Router) Use(mw ...Middleware) { rt.mw = append(rt.mw, mw...) }

// Mount registers resources.
func (rt *Router) Mount(ms ...Mountable) {
	for _, m := range ms {
		m.Mount(rt)
	}
}

// Handle registers a custom handler using net/http's pattern syntax, e.g.
// "GET /widgets/export". Custom routes are not in the OpenAPI document.
func (rt *Router) Handle(pattern string, h http.Handler) { rt.mux.Handle(pattern, h) }

// HandleFunc is Handle for a function.
func (rt *Router) HandleFunc(pattern string, f http.HandlerFunc) { rt.mux.HandleFunc(pattern, f) }

func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt.once.Do(func() {
		var h http.Handler = http.HandlerFunc(rt.dispatch)
		for i := len(rt.mw) - 1; i >= 0; i-- {
			h = rt.mw[i](h)
		}
		rt.handler = h
	})
	rt.handler.ServeHTTP(w, r)
}

// dispatch runs the mux but renders its 404/405 responses as JSON errors like
// every other error.
func (rt *Router) dispatch(w http.ResponseWriter, r *http.Request) {
	h, pattern := rt.mux.Handler(r)
	if pattern != "" {
		rt.mux.ServeHTTP(w, r) // (not h: ServeMux sets the path values)
		return
	}
	cw := &captureWriter{header: http.Header{}}
	h.ServeHTTP(cw, r)
	if allow := cw.header.Get("Allow"); allow != "" {
		w.Header().Set("Allow", allow)
	}
	switch cw.status {
	case http.StatusMethodNotAllowed:
		writeJSON(w, cw.status, errBody{Code: "method_not_allowed", Message: r.Method + " is not allowed on " + r.URL.Path})
	default:
		writeJSON(w, http.StatusNotFound, errBody{Code: KindNotFound.Code(), Message: r.URL.Path + " does not exist on this server"})
	}
}

type captureWriter struct {
	header http.Header
	status int
}

func (c *captureWriter) Header() http.Header         { return c.header }
func (c *captureWriter) Write(b []byte) (int, error) { return len(b), nil }
func (c *captureWriter) WriteHeader(s int)           { c.status = s }

type errBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

// writeError renders err. Only *Error values reach the client verbatim; any
// other error is logged and reported as an opaque 500.
func (rt *Router) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var pe *Error
	if asErr(err, &pe) {
		if pe.Kind == KindInternal {
			rt.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		} else {
			rt.log.Debug("request rejected", "method", r.Method, "path", r.URL.Path, "error", err)
		}
		writeJSON(w, pe.Kind.Status(), errBody{Code: pe.Kind.Code(), Message: pe.Message})
		return
	}
	rt.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
	writeJSON(w, http.StatusInternalServerError, errBody{Code: KindInternal.Code(), Message: "internal server error"})
}

func asErr(err error, target **Error) bool { return errors.As(err, target) }

func asMaxBytes(err error, target **http.MaxBytesError) bool { return errors.As(err, target) }
