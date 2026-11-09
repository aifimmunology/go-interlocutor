package interlocutor_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/aifimmunology/go-interlocutor"
	"github.com/aifimmunology/go-interlocutor/store/memory"
)

type Gadget struct {
	ID    string `json:"id" interlocutor:"id"`
	Name  string `json:"name" validate:"required"`
	Count int    `json:"count"`
}

// A resource is a record type plus a Store. Mount it on a Router and serve.
func ExampleNewResource() {
	router := interlocutor.NewRouter()
	router.Mount(interlocutor.NewResource("gadgets", memory.New[Gadget]()).AllowAnonymous().SkipAuthorize())

	call := func(method, path, body string) string {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		b, _ := io.ReadAll(w.Body)
		return fmt.Sprintf("%d %s", w.Code, strings.TrimSpace(string(b)))
	}

	fmt.Println(call("POST", "/gadgets", `{"id":"g1","name":"sprocket","count":3}`))
	fmt.Println(call("PUT", "/gadgets/g1", `{"count":0}`)) // sparse: name is untouched, zero is written
	fmt.Println(call("GET", "/gadgets?count=0", ""))
	fmt.Println(call("GET", "/gadgets?nope=1", "")) // unknown fields are rejected
	// Output:
	// 201 {"id":"g1","name":"sprocket","count":3}
	// 200 {"id":"g1","name":"sprocket","count":0}
	// 200 [{"id":"g1","name":"sprocket","count":0}]
	// 400 {"code":"bad_request","message":"cannot filter on unknown field \"nope\""}
}

// Hooks are chainable methods on the resource.
func ExampleResource_Authenticate() {
	router := interlocutor.NewRouter()
	router.Mount(interlocutor.NewResource("gadgets", memory.New[Gadget]()).
		Authenticate(func(r *http.Request) (*http.Request, error) {
			if r.Header.Get("Authorization") == "" {
				return nil, errors.New("missing credentials") // becomes 401
			}
			return r, nil
		}).
		Authorize(func(r *http.Request, op interlocutor.Operation) error {
			if op != interlocutor.OpList {
				return errors.New("read-only token") // becomes 403
			}
			return nil
		}))

	anon := httptest.NewRequest("GET", "/gadgets", nil)
	write := httptest.NewRequest("POST", "/gadgets", nil)
	write.Header.Set("Authorization", "token")
	for _, req := range []*http.Request{anon, write} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		fmt.Println(req.Method, w.Code)
	}
	// Output:
	// GET 401
	// POST 403
}
