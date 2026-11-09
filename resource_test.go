package interlocutor_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aifimmunology/go-interlocutor"
	"github.com/aifimmunology/go-interlocutor/store/memory"
	"github.com/google/uuid"
)

type Address struct {
	City string `json:"city"`
	Zip  string `json:"zip" validate:"required"`
}

type Widget struct {
	ID      uuid.UUID         `json:"id" interlocutor:"id"`
	Name    string            `json:"name" validate:"required"`
	Owner   string            `json:"owner" validate:"woco"`
	Size    int               `json:"size"`
	Active  bool              `json:"active"`
	Born    time.Time         `json:"born"`
	Labels  map[string]string `json:"labels"`
	Addr    *Address          `json:"addr"`
	Secret  string            `json:"secret,omitempty"`
	ETag    string            `json:"etag" interlocutor:"etag"`
	private int
}

type checked struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (c *checked) ValidateCreate() error {
	if c.Name == "bad" {
		return interlocutor.BadRequest("name may not be bad")
	}
	return nil
}
func (c *checked) Validate() error {
	if c.Name == "worse" {
		return errors.New("name may not be worse")
	}
	return nil
}

func do(t *testing.T, h http.Handler, method, path, body string, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func decode[V any](t *testing.T, w *httptest.ResponseRecorder) V {
	t.Helper()
	var v V
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decoding %q: %v", w.Body.String(), err)
	}
	return v
}

func status(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("status = %d, want %d; body: %s", w.Code, want, w.Body.String())
	}
}

func newRouter(opts ...func(*interlocutor.Resource[Widget])) (*interlocutor.Router, *memory.Store[Widget]) {
	st := memory.New[Widget]()
	res := interlocutor.NewResource("widgets", interlocutor.Store[Widget](st)).AllowAnonymous().SkipAuthorize()
	for _, o := range opts {
		o(res)
	}
	rt := interlocutor.NewRouter()
	rt.Mount(res)
	return rt, st
}

func TestCRUDRoundTrip(t *testing.T) {
	rt, _ := newRouter()

	w := do(t, rt, "POST", "/widgets", `{"name":"frob","owner":"ann","size":3}`)
	status(t, w, 201)
	created := decode[Widget](t, w)
	if created.ID == uuid.Nil || created.ETag == "" {
		t.Fatalf("server should assign id and etag: %+v", created)
	}
	if got := w.Header().Get("Location"); got != "/widgets/"+created.ID.String() {
		t.Fatalf("Location = %q", got)
	}
	if got := w.Header().Get("ETag"); got != `"`+created.ETag+`"` {
		t.Fatalf("ETag header = %q", got)
	}

	w = do(t, rt, "GET", "/widgets/"+created.ID.String(), "")
	status(t, w, 200)
	if got := decode[Widget](t, w); got.Name != "frob" || got.Size != 3 {
		t.Fatalf("get returned %+v", got)
	}

	// sparse update: only supplied fields change; zero values are writable
	w = do(t, rt, "PUT", "/widgets/"+created.ID.String(), `{"size":0,"active":true}`)
	status(t, w, 200)
	upd := decode[Widget](t, w)
	if upd.Size != 0 || !upd.Active || upd.Name != "frob" {
		t.Fatalf("update result %+v", upd)
	}
	if upd.ETag == created.ETag {
		t.Fatal("etag should change on update")
	}

	w = do(t, rt, "DELETE", "/widgets/"+created.ID.String(), "")
	status(t, w, 204)
	status(t, do(t, rt, "GET", "/widgets/"+created.ID.String(), ""), 404)
}

func TestErrorShape(t *testing.T) {
	rt, _ := newRouter()
	w := do(t, rt, "GET", "/widgets/"+uuid.NewString(), "")
	status(t, w, 404)
	e := decode[map[string]string](t, w)
	if e["code"] != "not_found" || e["message"] == "" {
		t.Fatalf("error body %v", e)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content-type %q", ct)
	}
}

func TestCreateValidation(t *testing.T) {
	rt, _ := newRouter()
	for name, tc := range map[string]struct {
		body string
		want int
	}{
		"missing required":        {`{"owner":"x"}`, 400},
		"nested required missing": {`{"name":"n","addr":{"city":"c"}}`, 400},
		"nested required present": {`{"name":"n","addr":{"zip":"1"}}`, 201},
		"malformed json":          {`{"name":`, 400},
		"wrong type":              {`{"name":"n","size":"big"}`, 400},
		"empty body":              {``, 400},
	} {
		t.Run(name, func(t *testing.T) { status(t, do(t, rt, "POST", "/widgets", tc.body), tc.want) })
	}
}

func TestValidatorInterfaces(t *testing.T) {
	st := memory.New[checked]()
	rt := interlocutor.NewRouter()
	rt.Mount(interlocutor.NewResource("checked", interlocutor.Store[checked](st)).AllowAnonymous().SkipAuthorize())
	status(t, do(t, rt, "POST", "/checked", `{"id":"1","name":"bad"}`), 400)   // ValidateCreate, interlocutor error kept
	status(t, do(t, rt, "POST", "/checked", `{"id":"2","name":"worse"}`), 201) // ValidateCreate wins over Validate
	status(t, do(t, rt, "PUT", "/checked/2", `{"name":"worse"}`), 422)         // Validate on update, plain error -> 422
	status(t, do(t, rt, "PUT", "/checked/2", `{"name":"fine"}`), 200)
}

func TestWriteOnceFieldsIgnoredOnUpdate(t *testing.T) {
	rt, _ := newRouter()
	c := decode[Widget](t, do(t, rt, "POST", "/widgets", `{"name":"n","owner":"ann"}`))
	w := do(t, rt, "PUT", "/widgets/"+c.ID.String(), `{"owner":"mallory","size":9}`)
	status(t, w, 200)
	if got := decode[Widget](t, w); got.Owner != "ann" || got.Size != 9 {
		t.Fatalf("woco field changed or update lost: %+v", got)
	}
	// an update containing only a woco field has nothing left to do
	status(t, do(t, rt, "PUT", "/widgets/"+c.ID.String(), `{"owner":"mallory"}`), 400)
}

func TestUpdateCannotChangeIDOrETag(t *testing.T) {
	rt, _ := newRouter()
	c := decode[Widget](t, do(t, rt, "POST", "/widgets", `{"name":"n"}`))
	other := uuid.NewString()
	w := do(t, rt, "PUT", "/widgets/"+c.ID.String(), `{"id":"`+other+`","etag":"mine","size":1}`)
	status(t, w, 200)
	got := decode[Widget](t, w)
	if got.ID != c.ID || got.ETag == "mine" {
		t.Fatalf("id/etag were client-writable: %+v", got)
	}
}

func TestETagConcurrency(t *testing.T) {
	rt, _ := newRouter()
	c := decode[Widget](t, do(t, rt, "POST", "/widgets", `{"name":"n"}`))
	path := "/widgets/" + c.ID.String()

	// If-None-Match with the current tag -> 304, no body
	w := do(t, rt, "GET", path, "", "If-None-Match", `"`+c.ETag+`"`)
	status(t, w, 304)
	if w.Body.Len() != 0 {
		t.Fatalf("304 had a body: %q", w.Body.String())
	}
	status(t, do(t, rt, "GET", path, "", "If-None-Match", `"other"`), 200)

	// If-Match with a stale tag -> 412 and nothing changes
	status(t, do(t, rt, "PUT", path, `{"size":5}`, "If-Match", `"stale"`), 412)
	if got := decode[Widget](t, do(t, rt, "GET", path, "")); got.Size != 0 {
		t.Fatalf("precondition-failed update changed data: %+v", got)
	}
	// If-Match with the current tag -> ok, tag rotates, old tag now stale
	status(t, do(t, rt, "PUT", path, `{"size":5}`, "If-Match", `"`+c.ETag+`"`), 200)
	status(t, do(t, rt, "PUT", path, `{"size":6}`, "If-Match", `"`+c.ETag+`"`), 412)
	// weak validators and lists are understood; * matches anything
	cur := decode[Widget](t, do(t, rt, "GET", path, ""))
	status(t, do(t, rt, "PUT", path, `{"size":7}`, "If-Match", `"nope", W/"`+cur.ETag+`"`), 200)
	status(t, do(t, rt, "PUT", path, `{"size":8}`, "If-Match", `*`), 200)
}

func seedWidgets(t *testing.T, rt http.Handler) {
	t.Helper()
	for _, b := range []string{
		`{"name":"apple","size":5,"active":true,"born":"2024-01-01T00:00:00Z","labels":{"env":"prod"}}`,
		`{"name":"Banana","size":10,"born":"2024-01-02T00:00:00Z","labels":{"env":"dev"}}`,
		`{"name":"cherry","size":10,"active":true,"born":"2024-01-03T00:00:00Z"}`,
		`{"name":"date","size":20,"active":true,"born":"2024-01-04T00:00:00Z"}`,
	} {
		status(t, do(t, rt, "POST", "/widgets", b), 201)
	}
}

func names(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	status(t, w, 200)
	var out []string
	for _, x := range decode[[]Widget](t, w) {
		out = append(out, x.Name)
	}
	return strings.Join(out, ",")
}

func TestListFiltersAndParams(t *testing.T) {
	rt, _ := newRouter()
	seedWidgets(t, rt)
	for name, tc := range map[string]struct{ url, want string }{
		"all":             {"/widgets?_sort=size&_sort=name", "apple,Banana,cherry,date"},
		"string filter":   {"/widgets?name=cherry", "cherry"},
		"int filter":      {"/widgets?size=10&_sort=name", "Banana,cherry"},
		"bool filter":     {"/widgets?active=false", "Banana"},
		"time filter":     {"/widgets?born=2024-01-03T00:00:00Z", "cherry"},
		"map path filter": {"/widgets?labels.env=prod", "apple"},
		"desc sort":       {"/widgets?_sort=-size&_sort=name", "date,Banana,cherry,apple"},
		"ci sort":         {"/widgets?_sort=name&case_insensitive=true", "apple,Banana,cherry,date"},
		"paging":          {"/widgets?_sort=name&case_insensitive=true&page_size=2&page_number=2", "cherry,date"},
		"paging w/ index": {"/widgets?_sort=name&case_insensitive=true&page_size=2&index=1", "Banana,cherry"},
		"no match is []":  {"/widgets?name=zzz", ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := names(t, do(t, rt, "GET", tc.url, "")); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
	if body := do(t, rt, "GET", "/widgets?name=zzz", "").Body.String(); strings.TrimSpace(body) != "[]" {
		t.Fatalf("empty list should encode as [], got %s", body)
	}
	t.Run("select", func(t *testing.T) {
		w := do(t, rt, "GET", "/widgets?name=apple&select=name&select=id", "")
		got := decode[[]map[string]any](t, w)
		if got[0]["name"] != "apple" || got[0]["size"] != float64(0) {
			t.Fatalf("select: %v", got)
		}
	})
	t.Run("count", func(t *testing.T) {
		w := do(t, rt, "GET", "/widgets?_count=true&active=true", "")
		if c := decode[map[string]int](t, w)["count"]; c != 3 {
			t.Fatalf("count %d", c)
		}
	})
	t.Run("distinct", func(t *testing.T) {
		w := do(t, rt, "GET", "/widgets?distinct_field=size", "")
		if u := decode[map[string][]float64](t, w)["uniqueValues"]; len(u) != 3 {
			t.Fatalf("distinct %v", u)
		}
	})
	t.Run("field names", func(t *testing.T) {
		w := do(t, rt, "GET", "/widgets?field_names=true", "")
		got := decode[[]string](t, w)
		if len(got) != 10 || got[0] != "id" {
			t.Fatalf("field names %v", got)
		}
	})
}

func TestListRejectsBadInput(t *testing.T) {
	rt, _ := newRouter()
	for name, url := range map[string]string{
		"unknown filter field": "/widgets?nope=1",
		"unknown sort field":   "/widgets?_sort=nope",
		"unknown select field": "/widgets?select=nope",
		"unknown distinct":     "/widgets?distinct_field=nope",
		"bad int":              "/widgets?size=abc",
		"bad bool":             "/widgets?active=maybe",
		"bad page size":        "/widgets?page_size=-1",
		"bad time":             "/widgets?born=yesterday",
		"bad id":               "", // handled below
		"injection in field":   "/widgets?name%27%20OR%201%3D1=x",
	} {
		if url == "" {
			continue
		}
		t.Run(name, func(t *testing.T) { status(t, do(t, rt, "GET", url, ""), 400) })
	}
	status(t, do(t, rt, "GET", "/widgets/not-a-uuid", ""), 400)
}

func TestQueryEndpoint(t *testing.T) {
	rt, _ := newRouter()
	seedWidgets(t, rt)
	q := func(body, qs string) *httptest.ResponseRecorder {
		return do(t, rt, "POST", "/widgets/filter"+qs, body)
	}
	for name, tc := range map[string]struct{ body, qs, want string }{
		"empty body = all":   {``, "?_sort=size&_sort=name", "apple,Banana,cherry,date"},
		"equality":           {`{"filter":{"name":"date"}}`, "", "date"},
		"$gt":                {`{"filter":{"size":{"$gt":5}}}`, "?_sort=size&_sort=name", "Banana,cherry,date"},
		"$in":                {`{"filter":{"size":{"$in":[5,20]}}}`, "?_sort=size", "apple,date"},
		"range":              {`{"filter":{"size":{"$gte":10,"$lt":20}}}`, "?_sort=name", "Banana,cherry"},
		"time bounds":        {`{"filter":{"born":{"$gte":"2024-01-03T00:00:00Z"}}}`, "?_sort=born", "cherry,date"},
		"combines w/ paging": {`{"filter":{"active":true}}`, "?_sort=size&_sort=name&page_size=2", "apple,cherry"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := names(t, q(tc.body, tc.qs)); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
	for name, body := range map[string]string{
		"no filter key":    `{"nope":1}`,
		"not json":         `{`,
		"unknown field":    `{"filter":{"nope":1}}`,
		"unknown operator": `{"filter":{"size":{"$where":"1"}}}`,
		"$in needs list":   `{"filter":{"size":{"$in":5}}}`,
		"bad value type":   `{"filter":{"size":"abc"}}`,
	} {
		t.Run(name, func(t *testing.T) { status(t, q(body, ""), 400) })
	}
}

func TestForbid(t *testing.T) {
	rt, _ := newRouter(func(r *interlocutor.Resource[Widget]) { r.Forbid(interlocutor.OpDelete, interlocutor.OpQuery) })
	id := uuid.NewString()
	w := do(t, rt, "DELETE", "/widgets/"+id, "")
	status(t, w, 405)
	if decode[map[string]string](t, w)["code"] != "method_not_allowed" {
		t.Fatalf("body %s", w.Body.String())
	}
	status(t, do(t, rt, "POST", "/widgets/filter", ""), 405)
	status(t, do(t, rt, "GET", "/widgets", ""), 200)
	spec := do(t, rt, "GET", "/openapi.json", "").Body.String()
	if strings.Contains(spec, `"delete"`) || strings.Contains(spec, "/widgets/filter") {
		t.Fatal("forbidden operations leaked into the OpenAPI document")
	}
}

func TestHooksOrderAndEffects(t *testing.T) {
	var order []string
	type ctxKey struct{}
	rt, _ := newRouter(func(r *interlocutor.Resource[Widget]) {
		r.Authenticate(func(req *http.Request) (*http.Request, error) {
			order = append(order, "auth")
			if req.Header.Get("X-User") == "" {
				return nil, interlocutor.Unauthorized("who are you?")
			}
			return req.WithContext(contextWith(req, ctxKey{}, req.Header.Get("X-User"))), nil
		}).Preprocess(func(req *http.Request) error {
			order = append(order, "pre")
			if req.Context().Value(ctxKey{}) != "ann" {
				return interlocutor.Forbidden("not ann")
			}
			return nil
		}).Postprocess(func(req *http.Request, w *Widget) error {
			order = append(order, "post")
			w.Secret = ""
			return nil
		})
	})
	status(t, do(t, rt, "GET", "/widgets", ""), 401)
	status(t, do(t, rt, "GET", "/widgets", "", "X-User", "bob"), 403)
	if strings.Join(order, ",") != "auth,auth,pre" {
		t.Fatalf("order %v", order)
	}
	order = nil
	w := do(t, rt, "POST", "/widgets", `{"name":"n","secret":"s3"}`, "X-User", "ann")
	status(t, w, 201)
	if decode[Widget](t, w).Secret != "" {
		t.Fatal("postprocess did not conceal")
	}
	if strings.Join(order, ",") != "auth,pre,post" {
		t.Fatalf("order %v", order)
	}
}

func TestRouterMiddlewareAndCustomRoutes(t *testing.T) {
	var hits []string
	mw := func(tag string) interlocutor.Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits = append(hits, tag)
				next.ServeHTTP(w, r)
			})
		}
	}
	st := memory.New[Widget]()
	res := interlocutor.NewResource("widgets", interlocutor.Store[Widget](st)).AllowAnonymous().SkipAuthorize().
		Use(mw("resource")).
		Handle("POST /{id}/archive", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, "archived "+r.PathValue("id"))
		})
	rt := interlocutor.NewRouter()
	rt.Use(mw("router"))
	rt.Mount(res)
	rt.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") })

	w := do(t, rt, "POST", "/widgets/42/archive", "")
	status(t, w, 200)
	if w.Body.String() != "archived 42" || strings.Join(hits, ",") != "router,resource" {
		t.Fatalf("body %q hits %v", w.Body.String(), hits)
	}
	status(t, do(t, rt, "GET", "/health", ""), 200)
}

func TestBuiltInRoutes(t *testing.T) {
	rt, _ := newRouter()
	w := do(t, rt, "GET", "/ping", "")
	status(t, w, 200)
	if decode[map[string]any](t, w)["message"] != "OK" {
		t.Fatalf("ping %s", w.Body.String())
	}
	w = do(t, rt, "GET", "/nope", "")
	status(t, w, 404)
	if decode[map[string]string](t, w)["code"] != "not_found" {
		t.Fatalf("404 body %s", w.Body.String())
	}
}

func TestOpenAPIDocument(t *testing.T) {
	rt, _ := newRouter()
	w := do(t, rt, "GET", "/openapi.json", "")
	status(t, w, 200)
	doc := decode[map[string]any](t, w)
	paths := doc["paths"].(map[string]any)
	for _, p := range []string{"/widgets", "/widgets/{id}", "/widgets/filter"} {
		if _, ok := paths[p]; !ok {
			t.Errorf("missing path %s", p)
		}
	}
	schema := doc["components"].(map[string]any)["schemas"].(map[string]any)["Widget"].(map[string]any)
	props := schema["properties"].(map[string]any)
	if props["born"].(map[string]any)["format"] != "date-time" || props["id"].(map[string]any)["format"] != "uuid" {
		t.Errorf("bad property schemas: %v", props)
	}
	if req := schema["required"].([]any); len(req) != 1 || req[0] != "name" {
		t.Errorf("required = %v", req)
	}
	if _, leaked := props["private"]; leaked {
		t.Error("unexported field in schema")
	}
}

func TestStoreFuncPerRequest(t *testing.T) {
	a, b := memory.New[Widget](), memory.New[Widget]()
	res := interlocutor.NewResource("widgets", interlocutor.Store[Widget](a)).AllowAnonymous().SkipAuthorize().
		StoreFunc(func(r *http.Request) (interlocutor.Store[Widget], error) {
			switch r.Header.Get("X-Tenant") {
			case "a":
				return a, nil
			case "b":
				return b, nil
			}
			return nil, interlocutor.BadRequest("no tenant")
		})
	rt := interlocutor.NewRouter()
	rt.Mount(res)
	status(t, do(t, rt, "POST", "/widgets", `{"name":"in-a"}`, "X-Tenant", "a"), 201)
	if got := names(t, do(t, rt, "GET", "/widgets", "", "X-Tenant", "b")); got != "" {
		t.Fatalf("tenant b sees %q", got)
	}
	if got := names(t, do(t, rt, "GET", "/widgets", "", "X-Tenant", "a")); got != "in-a" {
		t.Fatalf("tenant a sees %q", got)
	}
	status(t, do(t, rt, "GET", "/widgets", ""), 400)
}

func TestInternalErrorsAreOpaque(t *testing.T) {
	boom := errors.New("pq: password authentication failed for user admin")
	res := interlocutor.NewResource("widgets", interlocutor.Store[Widget](errStore{boom})).AllowAnonymous().SkipAuthorize()
	rt := interlocutor.NewRouter()
	rt.Mount(res)
	w := do(t, rt, "GET", "/widgets", "")
	status(t, w, 500)
	if strings.Contains(w.Body.String(), "password") {
		t.Fatalf("internal error detail leaked: %s", w.Body.String())
	}
}

func TestBodyLimit(t *testing.T) {
	rt, _ := newRouter(func(r *interlocutor.Resource[Widget]) { r.MaxBodyBytes(32) })
	status(t, do(t, rt, "POST", "/widgets", `{"name":"`+strings.Repeat("x", 100)+`"}`), 400)
}

func TestEmbeddingHelpers(t *testing.T) {
	st := memory.New[Widget]()
	rt := interlocutor.NewRouter(interlocutor.WithoutBuiltins())
	rt.Mount(interlocutor.NewResource("widgets", interlocutor.Store[Widget](st)).AllowAnonymous().SkipAuthorize().Forbid(interlocutor.OpDelete))

	req := func(m, p string) *http.Request { return httptest.NewRequest(m, p, nil) }
	for _, tc := range []struct {
		m, p string
		want bool
	}{
		{"GET", "/widgets", true},
		{"GET", "/widgets/" + uuid.NewString(), true},
		{"DELETE", "/widgets/" + uuid.NewString(), false}, // forbidden: not registered
		{"GET", "/ping", false},                           // built-ins disabled
		{"GET", "/openapi.json", false},
		{"GET", "/other", false},
	} {
		if got := rt.Matches(req(tc.m, tc.p)); got != tc.want {
			t.Errorf("Matches(%s %s) = %v, want %v", tc.m, tc.p, got, tc.want)
		}
	}
	status(t, do(t, rt, "GET", "/ping", ""), 404)
	if !strings.Contains(string(rt.OpenAPI()), "/widgets/{id}") {
		t.Error("OpenAPI() missing mounted paths")
	}
}
