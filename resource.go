package interlocutor

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"

	"github.com/aifimmunology/go-interlocutor/internal/model"
)

// Operation names one of the endpoints a Resource serves.
type Operation string

const (
	OpList   Operation = "list"   // GET    /path
	OpGet    Operation = "get"    // GET    /path/{id}
	OpCreate Operation = "create" // POST   /path
	OpUpdate Operation = "update" // PUT    /path/{id}
	OpDelete Operation = "delete" // DELETE /path/{id}
	OpQuery  Operation = "query"  // POST   /path/filter
	// OpCustom is what Authorize receives for routes added with Handle.
	OpCustom Operation = "custom"
)

// DefaultQueryPath is the sub-path of the query endpoint.
const DefaultQueryPath = "filter"

const defaultMaxBody = 4 << 20

// DefaultMaxPageSize caps how many records one list/query request can return.
const DefaultMaxPageSize = 1000

// Resource serves CRUD endpoints for record type T over a Store[T].
//
// Configure it with the chainable methods, then Router.Mount it:
//
//	router.Mount(interlocutor.NewResource("widgets", store).Forbid(interlocutor.OpDelete))
type Resource[T any] struct {
	path      string
	queryPath string
	store     Store[T]
	storeFor  func(*http.Request) (Store[T], error)
	info      *model.Info
	forbid    map[Operation]bool
	mw        []Middleware
	auth      func(*http.Request) (*http.Request, error)
	authz     func(*http.Request, Operation) error
	anon      bool // AllowAnonymous called
	noAuthz   bool // SkipAuthorize called
	pre       func(*http.Request) error
	post      func(*http.Request, *T) error
	afterDel  func(*http.Request, *T) error
	validate  func(Operation, *T) error
	maxBody   int64
	maxPage   int
	custom    []customRoute
	rt        *Router
}

type customRoute struct {
	pattern string
	h       http.HandlerFunc
}

// NewResource creates a Resource served at path (e.g. "widgets"). T must be a
// struct with an ID field; see the package documentation for the tags interlocutor
// understands.
func NewResource[T any](path string, store Store[T]) *Resource[T] {
	return &Resource[T]{
		path:      strings.Trim(path, "/"),
		queryPath: DefaultQueryPath,
		store:     store,
		info:      model.Of[T](),
		forbid:    map[Operation]bool{},
		maxBody:   defaultMaxBody,
		maxPage:   DefaultMaxPageSize,
	}
}

// Forbid disables operations; their routes are not registered, so clients get
// 405 and the operations are omitted from the OpenAPI document.
func (r *Resource[T]) Forbid(ops ...Operation) *Resource[T] {
	for _, o := range ops {
		r.forbid[o] = true
	}
	return r
}

// Use adds middleware around this resource's routes (custom routes included).
func (r *Resource[T]) Use(mw ...Middleware) *Resource[T] { r.mw = append(r.mw, mw...); return r }

// Authenticate sets the hook that establishes who is calling. It runs first
// on every request (custom routes included). It may return a replacement
// request (e.g. with the user in its context) or an error. A plain error is
// answered with 401 Unauthorized and its text as the message; an *Error
// (e.g. one built with Forbidden or Wrap) is passed through unchanged, which
// lets you report infrastructure failures as 500s.
//
// A Resource is secure by default: unless Authenticate is set or
// AllowAnonymous is called, every request is refused with 401 and a message
// saying so.
func (r *Resource[T]) Authenticate(f func(*http.Request) (*http.Request, error)) *Resource[T] {
	r.auth = f
	return r
}

// Authorize sets the hook that decides whether the caller may perform op. It
// runs after Authenticate (so it can read the user from the request context)
// and before anything touches the store. op is one of the Op* constants;
// routes added with Handle report OpCustom. A plain error is answered with
// 403 Forbidden and its text as the message; an *Error passes through.
//
// Like authentication, authorization is required: unless Authorize is set or
// SkipAuthorize is called, every request is refused with 403 and a message
// saying so.
func (r *Resource[T]) Authorize(f func(*http.Request, Operation) error) *Resource[T] {
	r.authz = f
	return r
}

// AllowAnonymous explicitly turns authentication off: requests are served
// without any Authenticate check. It is the only way to run a Resource
// without Authenticate. If an Authenticate hook is also set, the hook still
// runs.
func (r *Resource[T]) AllowAnonymous() *Resource[T] { r.anon = true; return r }

// SkipAuthorize explicitly turns authorization off: any caller that passes
// authentication may perform every operation. It is the only way to run a
// Resource without Authorize. If an Authorize hook is also set, the hook
// still runs.
func (r *Resource[T]) SkipAuthorize() *Resource[T] { r.noAuthz = true; return r }

// access runs the authentication and authorization gates for one request.
// It fails closed: a missing, unacknowledged gate refuses the request.
func (r *Resource[T]) access(req *http.Request, op Operation) (*http.Request, error) {
	switch {
	case r.auth != nil:
		nr, err := r.auth(req)
		if err != nil {
			return nil, asKind(err, KindUnauthorized)
		}
		if nr != nil {
			req = nr
		}
	case !r.anon:
		return nil, Unauthorized("authentication is not configured for resource %q: the server must call Authenticate(...) on it, or explicitly opt out with AllowAnonymous()", r.path)
	}
	switch {
	case r.authz != nil:
		if err := r.authz(req, op); err != nil {
			return nil, asKind(err, KindForbidden)
		}
	case !r.noAuthz:
		return nil, Forbidden("authorization is not configured for resource %q: the server must call Authorize(...) on it, or explicitly opt out with SkipAuthorize()", r.path)
	}
	return req, nil
}

// asKind leaves *Error values alone and turns anything else into an Error of
// kind k carrying err's text.
func asKind(err error, k Kind) error {
	var e *Error
	if errors.As(err, &e) {
		return err
	}
	return &Error{Kind: k, Message: err.Error(), Err: err}
}

// Preprocess sets a hook that runs after authentication and before the
// operation; return an error to reject the request.
func (r *Resource[T]) Preprocess(f func(*http.Request) error) *Resource[T] { r.pre = f; return r }

// Postprocess sets a hook that runs on every record about to be returned
// (singly or in lists), after the store call. It may modify the record in
// place, e.g. to conceal fields.
func (r *Resource[T]) Postprocess(f func(*http.Request, *T) error) *Resource[T] {
	r.post = f
	return r
}

// AfterDelete sets a hook that runs after a record has been deleted and
// receives the record exactly as it was removed (Store.Delete returns it
// atomically), e.g. to notify another service.
//
// The record is already gone when the hook runs. If the hook returns an error
// the client gets that error but the delete is not undone. If the
// notification must not be lost, enqueue it durably (outbox) instead of
// calling out inline. Postprocess does not run on the record passed to the
// hook.
func (r *Resource[T]) AfterDelete(f func(*http.Request, *T) error) *Resource[T] {
	r.afterDel = f
	return r
}

// Validate sets a hook for custom validation. For OpCreate it receives the
// full new record; for OpUpdate it receives a record holding only the fields
// present in the request (updates are sparse).
func (r *Resource[T]) Validate(f func(Operation, *T) error) *Resource[T] { r.validate = f; return r }

// StoreFunc chooses the Store per request instead of using the fixed one,
// e.g. for multi-tenant routing.
func (r *Resource[T]) StoreFunc(f func(*http.Request) (Store[T], error)) *Resource[T] {
	r.storeFor = f
	return r
}

// QueryPath changes the sub-path of the query endpoint (default "filter").
func (r *Resource[T]) QueryPath(p string) *Resource[T] { r.queryPath = strings.Trim(p, "/"); return r }

// MaxBodyBytes limits request bodies (default 4 MiB).
func (r *Resource[T]) MaxBodyBytes(n int64) *Resource[T] { r.maxBody = n; return r }

// MaxPageSize caps the records returned by one list or query request
// (default DefaultMaxPageSize). It applies when page_size is absent or larger
// than n; clients page with page_number. Pass 0 to remove the cap.
func (r *Resource[T]) MaxPageSize(n int) *Resource[T] { r.maxPage = n; return r }

// Handle adds a custom route beneath the resource path. pattern is
// "METHOD /sub/path" using net/http syntax, relative to the resource, e.g.
// "POST /{id}/archive". Resource middleware and the Authenticate/Authorize
// gates apply (Authorize sees OpCustom); path values such as
// {id} are available via req.PathValue.
func (r *Resource[T]) Handle(pattern string, h http.HandlerFunc) *Resource[T] {
	r.custom = append(r.custom, customRoute{pattern, h})
	return r
}

func (r *Resource[T]) getStore(req *http.Request) (Store[T], error) {
	if r.storeFor != nil {
		return r.storeFor(req)
	}
	return r.store, nil
}

// Mount implements Mountable.
func (r *Resource[T]) Mount(rt *Router) {
	r.rt = rt
	if r.auth == nil && !r.anon {
		rt.log.Warn("resource has no Authenticate hook: all requests will get 401", "resource", r.path)
	}
	if r.authz == nil && !r.noAuthz {
		rt.log.Warn("resource has no Authorize hook: all requests will get 403", "resource", r.path)
	}
	base := "/" + r.path
	reg := func(op Operation, method, suffix string, h func(http.ResponseWriter, *http.Request, Store[T]) error) {
		if r.forbid[op] {
			return
		}
		rt.mux.Handle(method+" "+base+suffix, r.chain(r.crud(op, h)))
	}
	reg(OpList, "GET", "", r.list)
	reg(OpCreate, "POST", "", r.create)
	reg(OpGet, "GET", "/{id}", r.get)
	reg(OpUpdate, "PUT", "/{id}", r.update)
	reg(OpDelete, "DELETE", "/{id}", r.del)
	reg(OpQuery, "POST", "/"+r.queryPath, r.query)
	for _, c := range r.custom {
		method, sub, ok := strings.Cut(c.pattern, " ")
		if !ok {
			panic(fmt.Sprintf("interlocutor: custom route %q must look like \"METHOD /path\"", c.pattern))
		}
		rt.mux.Handle(method+" "+base+sub, r.chain(r.guarded(c.h)))
	}
	r.document(rt)
}

func (r *Resource[T]) chain(h http.Handler) http.Handler {
	for i := len(r.mw) - 1; i >= 0; i-- {
		h = r.mw[i](h)
	}
	return h
}

// guarded wraps a custom handler in the authentication and authorization
// gates.
func (r *Resource[T]) guarded(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		nr, err := r.access(req, OpCustom)
		if err != nil {
			r.rt.writeError(w, req, err)
			return
		}
		h(w, nr)
	})
}

// crud wraps an operation with body limiting, the auth hooks and error
// rendering.
func (r *Resource[T]) crud(op Operation, f func(http.ResponseWriter, *http.Request, Store[T]) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Body != nil {
			req.Body = http.MaxBytesReader(w, req.Body, r.maxBody)
		}
		err := func() error {
			nr, err := r.access(req, op)
			if err != nil {
				return err
			}
			req = nr
			if r.pre != nil {
				if err := r.pre(req); err != nil {
					return err
				}
			}
			st, err := r.getStore(req)
			if err != nil {
				return err
			}
			return f(w, req, st)
		}()
		if err != nil {
			r.rt.writeError(w, req, err)
		}
	})
}

func (r *Resource[T]) readBody(req *http.Request) ([]byte, error) {
	b, err := io.ReadAll(req.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if asMaxBytes(err, &mbe) {
			return nil, BadRequest("request body exceeds %d bytes", r.maxBody)
		}
		return nil, BadRequest("unable to read request body: %v", err)
	}
	return b, nil
}

func (r *Resource[T]) finish(req *http.Request, v *T) error {
	if r.post != nil {
		return r.post(req, v)
	}
	return nil
}

func (r *Resource[T]) etagOf(v *T) string {
	return r.info.GetETag(reflect.ValueOf(v).Elem())
}

func (r *Resource[T]) setETag(w http.ResponseWriter, v *T) {
	if e := r.etagOf(v); e != "" {
		w.Header().Set("ETag", `"`+e+`"`)
	}
}

func (r *Resource[T]) id(req *http.Request) (any, string, error) {
	raw := req.PathValue("id")
	if raw == "" {
		return nil, "", BadRequest("request did not provide id")
	}
	id, err := r.info.ParseID(raw)
	if err != nil {
		return nil, "", BadRequest("invalid id %q: %v", raw, err)
	}
	return id, raw, nil
}

// ---- operations ----

func (r *Resource[T]) list(w http.ResponseWriter, req *http.Request, st Store[T]) error {
	lp, err := parseListParams(req)
	if err != nil {
		return err
	}
	raw := make(map[string]any, len(lp.filter))
	for k, v := range lp.filter {
		raw[k] = v
	}
	return r.runFind(w, req, st, raw, lp)
}

func (r *Resource[T]) query(w http.ResponseWriter, req *http.Request, st Store[T]) error {
	lp, err := parseListParams(req)
	if err != nil {
		return err
	}
	body, err := r.readBody(req)
	if err != nil {
		return err
	}
	var raw map[string]any
	if len(strings.TrimSpace(string(body))) > 0 {
		var q struct {
			Filter map[string]any `json:"filter"`
		}
		if err := json.Unmarshal(body, &q); err != nil {
			return BadRequest("invalid query: %v", err)
		}
		if q.Filter == nil {
			return BadRequest("non-empty query body %q had no filter field", string(body))
		}
		raw = q.Filter
	}
	// query-string params other than the reserved ones are ignored here:
	// the body is the filter.
	return r.runFind(w, req, st, raw, lp)
}

func (r *Resource[T]) runFind(w http.ResponseWriter, req *http.Request, st Store[T], rawFilter map[string]any, lp *listParams) error {
	if lp.fieldNames {
		writeJSON(w, http.StatusOK, r.info.Names())
		return nil
	}
	filter, err := coerceFilter(r.info, rawFilter)
	if err != nil {
		return err
	}
	if err := checkPage(r.info, lp.page); err != nil {
		return err
	}
	switch {
	case lp.distinctField != "":
		d, ok := st.(Distincter)
		if !ok {
			return NotImplemented("this store does not support distinct_field")
		}
		if _, ok := r.info.Resolve(lp.distinctField); !ok {
			return BadRequest("cannot get distinct values of unknown field %q", lp.distinctField)
		}
		vals, err := d.Distinct(req.Context(), lp.distinctField, filter)
		if err != nil {
			return err
		}
		if vals == nil {
			vals = []any{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"uniqueValues": vals})
	case lp.count:
		c, ok := st.(Counter)
		if !ok {
			return NotImplemented("this store does not support _count")
		}
		n, err := c.Count(req.Context(), filter)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"count": n})
	default:
		page := lp.page
		if r.maxPage > 0 && (page.PageSize == 0 || page.PageSize > r.maxPage) {
			page.PageSize = r.maxPage
		}
		items, err := st.Find(req.Context(), filter, page)
		if err != nil {
			return err
		}
		if items == nil {
			items = []T{}
		}
		for i := range items {
			if err := r.finish(req, &items[i]); err != nil {
				return err
			}
		}
		writeJSON(w, http.StatusOK, items)
	}
	return nil
}

func (r *Resource[T]) get(w http.ResponseWriter, req *http.Request, st Store[T]) error {
	id, _, err := r.id(req)
	if err != nil {
		return err
	}
	v, err := st.Get(req.Context(), id)
	if err != nil {
		return err
	}
	if e := r.etagOf(v); e != "" && contains(parseETags(req.Header.Values("If-None-Match")), e) {
		w.Header().Set("ETag", `"`+e+`"`)
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	if err := r.finish(req, v); err != nil {
		return err
	}
	r.setETag(w, v)
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (r *Resource[T]) create(w http.ResponseWriter, req *http.Request, st Store[T]) error {
	body, err := r.readBody(req)
	if err != nil {
		return err
	}
	if len(body) == 0 {
		return BadRequest("request body was empty")
	}
	v := new(T)
	if err := json.Unmarshal(body, v); err != nil {
		return BadRequest("couldn't parse request body as %s: %v", r.info.Type.Name(), err)
	}
	rv := reflect.ValueOf(v).Elem()
	r.info.GenerateID(rv)
	if err := r.runValidators(OpCreate, v); err != nil {
		return err
	}
	if err := validateRequired(rv, ""); err != nil {
		return err
	}
	if r.info.ETag != nil {
		rv.FieldByIndex(r.info.ETag.Index).SetString(model.NewETag())
	}
	out, err := st.Create(req.Context(), v)
	if err != nil {
		return err
	}
	if err := r.finish(req, out); err != nil {
		return err
	}
	r.setETag(w, out)
	if id := r.info.GetID(reflect.ValueOf(out).Elem()); id != "" {
		w.Header().Set("Location", "/"+r.path+"/"+url.PathEscape(id))
	}
	writeJSON(w, http.StatusCreated, out)
	return nil
}

func (r *Resource[T]) update(w http.ResponseWriter, req *http.Request, st Store[T]) error {
	id, rawID, err := r.id(req)
	if err != nil {
		return err
	}
	body, err := r.readBody(req)
	if err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return BadRequest("update body must be a JSON object")
	}
	delete(fields, r.info.ID.JSON)
	stripWoco(r.info, fields)
	if r.info.ETag != nil {
		delete(fields, r.info.ETag.JSON) // clients don't set ETags
	}

	patch := Patch{}
	for name, rawVal := range fields {
		f, ok := r.info.Field(name)
		if !ok {
			continue // unknown fields are ignored, like encoding/json
		}
		ptr := reflect.New(f.Type)
		if err := json.Unmarshal(rawVal, ptr.Interface()); err != nil {
			return BadRequest("invalid value for field %q: %v", name, err)
		}
		patch[name] = ptr.Elem().Interface()
	}
	if len(patch) == 0 {
		return BadRequest("no valid update data found in request")
	}

	sparse := new(T)
	filtered, _ := json.Marshal(fields)
	if err := json.Unmarshal(filtered, sparse); err != nil {
		return BadRequest("couldn't parse request body as %s: %v", r.info.Type.Name(), err)
	}
	_ = r.info.SetID(reflect.ValueOf(sparse).Elem(), rawID)
	if err := r.runValidators(OpUpdate, sparse); err != nil {
		return err
	}

	var cond Filter
	if tags := parseETags(req.Header.Values("If-Match")); len(tags) > 0 && r.info.ETag != nil && !contains(tags, "*") {
		in := make([]any, len(tags))
		for i, t := range tags {
			in[i] = t
		}
		cond = Filter{r.info.ETag.JSON: map[string]any{OpIn: in}}
	}
	if r.info.ETag != nil {
		patch[r.info.ETag.JSON] = model.NewETag()
	}

	out, err := st.Update(req.Context(), id, patch, cond)
	if err != nil {
		return err
	}
	if err := r.finish(req, out); err != nil {
		return err
	}
	r.setETag(w, out)
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (r *Resource[T]) del(w http.ResponseWriter, req *http.Request, st Store[T]) error {
	id, _, err := r.id(req)
	if err != nil {
		return err
	}
	deleted, err := st.Delete(req.Context(), id)
	if err != nil {
		return err
	}
	if r.afterDel != nil {
		if err := r.afterDel(req, deleted); err != nil {
			return err
		}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ---- validation hooks ----

// Validator, CreateValidator and UpdateValidator may be implemented (on *T)
// by record types for custom validation. The operation-specific method wins
// over Validate. On update they see only the fields present in the request.
type Validator interface{ Validate() error }
type CreateValidator interface{ ValidateCreate() error }
type UpdateValidator interface{ ValidateUpdate() error }

func (r *Resource[T]) runValidators(op Operation, v *T) error {
	var err error
	done := false
	switch op {
	case OpCreate:
		if x, ok := any(v).(CreateValidator); ok {
			err, done = x.ValidateCreate(), true
		}
	case OpUpdate:
		if x, ok := any(v).(UpdateValidator); ok {
			err, done = x.ValidateUpdate(), true
		}
	}
	if !done {
		if x, ok := any(v).(Validator); ok {
			err = x.Validate()
		}
	}
	if err == nil && r.validate != nil {
		err = r.validate(op, v)
	}
	return asValidation(err)
}

func asValidation(err error) error {
	if err == nil {
		return nil
	}
	var pe *Error
	if asErr(err, &pe) {
		return err
	}
	return ValidationFailed("%s", err.Error())
}
