package interlocutor_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	interlocutor "github.com/aifimmunology/go-interlocutor"
	"github.com/aifimmunology/go-interlocutor/store/memory"
)

func authRouter(cfg func(*interlocutor.Resource[Widget]) *interlocutor.Resource[Widget]) *interlocutor.Router {
	rt := interlocutor.NewRouter()
	res := interlocutor.NewResource("widgets", interlocutor.Store[Widget](memory.New[Widget]()))
	res.Handle("GET /ping2", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	rt.Mount(cfg(res))
	return rt
}

var allRoutes = [][2]string{
	{"GET", "/widgets"}, {"GET", "/widgets/x"}, {"POST", "/widgets"},
	{"PUT", "/widgets/x"}, {"DELETE", "/widgets/x"}, {"POST", "/widgets/filter"},
	{"GET", "/widgets/ping2"},
}

func TestSecureByDefault(t *testing.T) {
	rt := authRouter(func(r *interlocutor.Resource[Widget]) *interlocutor.Resource[Widget] { return r })
	for _, c := range allRoutes {
		w := do(t, rt, c[0], c[1], "")
		if w.Code != 401 || !strings.Contains(w.Body.String(), "AllowAnonymous") {
			t.Errorf("%v: got %d %s, want 401 mentioning AllowAnonymous", c, w.Code, w.Body)
		}
	}
}

func TestAnonymousStillNeedsAuthorize(t *testing.T) {
	rt := authRouter(func(r *interlocutor.Resource[Widget]) *interlocutor.Resource[Widget] { return r.AllowAnonymous() })
	for _, c := range allRoutes {
		w := do(t, rt, c[0], c[1], "")
		if w.Code != 403 || !strings.Contains(w.Body.String(), "SkipAuthorize") {
			t.Errorf("%v: got %d %s, want 403 mentioning SkipAuthorize", c, w.Code, w.Body)
		}
	}
}

func TestAuthenticatedStillNeedsAuthorize(t *testing.T) {
	rt := authRouter(func(r *interlocutor.Resource[Widget]) *interlocutor.Resource[Widget] {
		return r.Authenticate(func(q *http.Request) (*http.Request, error) { return q, nil })
	})
	if w := do(t, rt, "GET", "/widgets", ""); w.Code != 403 {
		t.Fatalf("got %d, want 403", w.Code)
	}
}

func TestExplicitOptOutServes(t *testing.T) {
	rt := authRouter(func(r *interlocutor.Resource[Widget]) *interlocutor.Resource[Widget] {
		return r.AllowAnonymous().SkipAuthorize()
	})
	if w := do(t, rt, "GET", "/widgets", ""); w.Code != 200 {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if w := do(t, rt, "GET", "/widgets/ping2", ""); w.Code != 200 {
		t.Fatalf("custom: got %d", w.Code)
	}
}

func TestAuthErrorsMapToStatus(t *testing.T) {
	var gotOp interlocutor.Operation
	rt := authRouter(func(r *interlocutor.Resource[Widget]) *interlocutor.Resource[Widget] {
		return r.Authenticate(func(q *http.Request) (*http.Request, error) {
			if q.Header.Get("X-User") == "" {
				return nil, errors.New("who are you")
			}
			return q, nil
		}).Authorize(func(q *http.Request, op interlocutor.Operation) error {
			gotOp = op
			if q.Header.Get("X-User") != "admin" {
				return errors.New("admins only")
			}
			return nil
		})
	})
	if w := do(t, rt, "GET", "/widgets", ""); w.Code != 401 || !strings.Contains(w.Body.String(), "who are you") {
		t.Errorf("authn: %d %s", w.Code, w.Body)
	}
	w := do(t, rt, "GET", "/widgets", "", "X-User", "bob")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "admins only") {
		t.Errorf("authz: %d %s", w.Code, w.Body)
	}
	if w := do(t, rt, "GET", "/widgets", "", "X-User", "admin"); w.Code != 200 || gotOp != interlocutor.OpList {
		t.Errorf("ok: %d op=%s", w.Code, gotOp)
	}
	do(t, rt, "GET", "/widgets/ping2", "", "X-User", "admin")
	if gotOp != interlocutor.OpCustom {
		t.Errorf("custom op = %s", gotOp)
	}
}

func TestAuthRunsBeforeStore(t *testing.T) {
	rt := interlocutor.NewRouter()
	rt.Mount(interlocutor.NewResource("widgets", interlocutor.Store[Widget](errStore{errors.New("boom")})))
	if w := do(t, rt, "GET", "/widgets", ""); w.Code != 401 {
		t.Fatalf("got %d, want 401 before store is touched", w.Code)
	}
}

type delStore struct {
	interlocutor.Store[Widget]
	calls []string
}

func (d *delStore) Get(ctx context.Context, id any) (*Widget, error) {
	d.calls = append(d.calls, "get")
	return d.Store.Get(ctx, id)
}
func (d *delStore) Delete(ctx context.Context, id any) (*Widget, error) {
	d.calls = append(d.calls, "delete")
	return d.Store.Delete(ctx, id)
}

func TestAfterDelete(t *testing.T) {
	ds := &delStore{Store: memory.New[Widget]()}
	var seen *Widget
	var hookErr error
	rt := interlocutor.NewRouter()
	rt.Mount(interlocutor.NewResource("widgets", interlocutor.Store[Widget](ds)).AllowAnonymous().SkipAuthorize().
		AfterDelete(func(r *http.Request, w *Widget) error { seen = w; return hookErr }))

	w := do(t, rt, "POST", "/widgets", `{"name":"kept"}`)
	status(t, w, 201)
	id := decode[Widget](t, w).ID.String()
	ds.calls = nil

	status(t, do(t, rt, "DELETE", "/widgets/"+id, ""), 204)
	if seen == nil || seen.Name != "kept" {
		t.Fatalf("hook saw %+v", seen)
	}
	if strings.Join(ds.calls, ",") != "delete" { // atomic: no separate Get
		t.Fatalf("calls = %v", ds.calls)
	}
	status(t, do(t, rt, "GET", "/widgets/"+id, ""), 404)

	seen = nil
	status(t, do(t, rt, "DELETE", "/widgets/"+id, ""), 404)
	if seen != nil {
		t.Fatal("hook ran for missing record")
	}

	w = do(t, rt, "POST", "/widgets", `{"name":"x"}`)
	id = decode[Widget](t, w).ID.String()
	hookErr = errors.New("downstream down")
	status(t, do(t, rt, "DELETE", "/widgets/"+id, ""), 500)
	status(t, do(t, rt, "GET", "/widgets/"+id, ""), 404) // delete was not undone
}

func TestDeleteNeverReadsSeparately(t *testing.T) {
	ds := &delStore{Store: memory.New[Widget]()}
	rt := interlocutor.NewRouter()
	rt.Mount(interlocutor.NewResource("widgets", interlocutor.Store[Widget](ds)).AllowAnonymous().SkipAuthorize())
	id := decode[Widget](t, do(t, rt, "POST", "/widgets", `{"name":"x"}`)).ID.String()
	ds.calls = nil
	do(t, rt, "DELETE", "/widgets/"+id, "")
	if strings.Join(ds.calls, ",") != "delete" {
		t.Fatalf("calls = %v", ds.calls)
	}
}
