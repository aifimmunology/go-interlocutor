package interlocutor_test

import (
	"fmt"
	"net/url"
	"testing"

	"github.com/aifimmunology/go-interlocutor"
	"github.com/aifimmunology/go-interlocutor/store/memory"
)

type Doc struct {
	ID   string         `json:"id"`
	Name string         `json:"name"`
	Meta map[string]any `json:"meta"`
	Data any            `json:"data"`
}

func docRouter() *interlocutor.Router {
	rt := interlocutor.NewRouter()
	rt.Mount(interlocutor.NewResource("docs", interlocutor.Store[Doc](memory.New[Doc]())).AllowAnonymous().SkipAuthorize())
	return rt
}

// Filters arrive from untrusted clients and end up in database queries.
// Operators are accepted only from the allow-list at the top of a field's
// condition; anywhere else they must be refused with a 400 (never reach the
// store, and never surface as a 500).
func TestHostileFilterInput(t *testing.T) {
	rt := docRouter()
	status(t, do(t, rt, "POST", "/docs", `{"id":"1","name":"n","meta":{"x":1}}`), 201)

	for name, body := range map[string]string{
		"operator not on allow-list":     `{"filter":{"meta.x":{"$where":"sleep(1000)"}}}`,
		"operator mixed with plain key":  `{"filter":{"meta.x":{"$gt":1,"a":2}}}`,
		"operator nested in a literal":   `{"filter":{"data":{"a":{"$ne":1}}}}`,
		"operator inside $in element":    `{"filter":{"meta.x":{"$in":[{"$gt":1}]}}}`,
		"operator deep in an array":      `{"filter":{"data":[[{"$gt":1}]]}}`,
		"map where a string is expected": `{"filter":{"name":{"$eq":{"$gt":1}}}}`,
		"number where a string is":       `{"filter":{"name":5}}`,
		"top-level $or":                  `{"filter":{"$or":[{"id":"1"}]}}`,
		"top-level $where":               `{"filter":{"$where":"1"}}`,
		"$-prefixed map key in path":     `{"filter":{"meta.$where":1}}`,
		"positional path":                `{"filter":{"meta.$":1}}`,
		"empty path segment":             `{"filter":{"meta..x":1}}`,
		"trailing dot":                   `{"filter":{"meta.":1}}`,
		"unknown field":                  `{"filter":{"nope":1}}`,
		"$in not a list":                 `{"filter":{"name":{"$in":"a"}}}`,
		"$nin not a list":                `{"filter":{"name":{"$nin":{"a":1}}}}`,
	} {
		t.Run("POST/"+name, func(t *testing.T) {
			if w := do(t, rt, "POST", "/docs/filter", body); w.Code != 400 {
				t.Fatalf("want 400, got %d: %s", w.Code, w.Body.String())
			}
		})
	}

	for name, q := range map[string]string{
		"sort by operator path":   "_sort=" + url.QueryEscape("meta.$x"),
		"sort by empty segment":   "_sort=" + url.QueryEscape("meta..x"),
		"select unknown":          "select=" + url.QueryEscape("$x"),
		"select nested path":      "select=meta.x",
		"distinct operator path":  "distinct_field=" + url.QueryEscape("meta.$x"),
		"distinct trailing dot":   "distinct_field=meta.",
		"filter key is operator":  url.QueryEscape("$where") + "=1",
		"filter key with quote":   url.QueryEscape("name' OR '1'='1") + "=x",
		"filter key with newline": url.QueryEscape("name\n") + "=x",
	} {
		t.Run("GET/"+name, func(t *testing.T) {
			if w := do(t, rt, "GET", "/docs?"+q, ""); w.Code != 400 {
				t.Fatalf("want 400, got %d: %s", w.Code, w.Body.String())
			}
		})
	}

	// the legitimate neighbours of the cases above still work
	for name, body := range map[string]string{
		"literal map equality":    `{"filter":{"data":{"a":1}}}`,
		"map path equality":       `{"filter":{"meta.x":1}}`,
		"operator on a map path":  `{"filter":{"meta.x":{"$gte":1}}}`,
		"$in with plain literals": `{"filter":{"name":{"$in":["a","n"]}}}`,
		"empty filter object":     `{"filter":{}}`,
	} {
		t.Run("ok/"+name, func(t *testing.T) { status(t, do(t, rt, "POST", "/docs/filter", body), 200) })
	}
}

func TestHostileInputIsNeverA500(t *testing.T) {
	rt := docRouter()
	// a grab bag of nasty filters: whatever happens, the answer is 2xx/4xx
	for i, body := range []string{
		`{"filter":{"meta.x":{"$in":[]}}}`,
		`{"filter":{"meta.x":{"$gt":null}}}`,
		`{"filter":{"name":null}}`,
		`{"filter":null}`,
		`{"filter":[]}`,
		`{"filter":"x"}`,
		`[]`,
		`null`,
		`{"filter":{"name":{"$in":[null,null]}}}`,
		`{"filter":{"data":{}}}`,
		`{"filter":{"meta":{"x":{"y":{"z":1}}}}}`,
	} {
		w := do(t, rt, "POST", "/docs/filter", body)
		if w.Code >= 500 {
			t.Errorf("case %d (%s): %d %s", i, body, w.Code, w.Body.String())
		}
	}
}

func TestMaxPageSize(t *testing.T) {
	seed := func(r *interlocutor.Resource[Doc]) *interlocutor.Router {
		rt := interlocutor.NewRouter()
		rt.Mount(r)
		for i := 0; i < 5; i++ {
			status(t, do(t, rt, "POST", "/docs", fmt.Sprintf(`{"id":"%d","name":"n%d"}`, i, i)), 201)
		}
		return rt
	}
	count := func(rt *interlocutor.Router, url string) int {
		w := do(t, rt, "GET", url, "")
		status(t, w, 200)
		return len(decode[[]Doc](t, w))
	}
	capped := seed(interlocutor.NewResource("docs", interlocutor.Store[Doc](memory.New[Doc]())).AllowAnonymous().SkipAuthorize().MaxPageSize(2))
	if n := count(capped, "/docs"); n != 2 {
		t.Errorf("no page_size: got %d, want the cap (2)", n)
	}
	if n := count(capped, "/docs?page_size=100"); n != 2 {
		t.Errorf("oversized page_size: got %d, want the cap (2)", n)
	}
	if n := count(capped, "/docs?page_size=1"); n != 1 {
		t.Errorf("smaller page_size must be honored: got %d", n)
	}
	if n := count(capped, "/docs?_sort=id&page_number=3"); n != 1 {
		t.Errorf("paging past the cap: page 3 of 5 at size 2 should hold 1, got %d", n)
	}
	if w := do(t, capped, "POST", "/docs/filter", ``); len(decode[[]Doc](t, w)) != 2 {
		t.Errorf("query endpoint is not capped: %s", w.Body.String())
	}
	if c := decode[map[string]int](t, do(t, capped, "GET", "/docs?_count=true", ""))["count"]; c != 5 {
		t.Errorf("_count must see every record, not just a page: got %d", c)
	}
	unlimited := seed(interlocutor.NewResource("docs", interlocutor.Store[Doc](memory.New[Doc]())).AllowAnonymous().SkipAuthorize().MaxPageSize(0))
	if n := count(unlimited, "/docs"); n != 5 {
		t.Errorf("MaxPageSize(0) should be unlimited, got %d", n)
	}
	if interlocutor.DefaultMaxPageSize != 1000 {
		t.Errorf("DefaultMaxPageSize changed to %d: update docs and MIGRATION notes", interlocutor.DefaultMaxPageSize)
	}
}
