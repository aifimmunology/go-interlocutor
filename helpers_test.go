package interlocutor_test

import (
	"context"
	"net/http"

	"github.com/aifimmunology/go-interlocutor"
)

func contextWith(r *http.Request, k, v any) context.Context {
	return context.WithValue(r.Context(), k, v)
}

// errStore fails every call with a plain (non-interlocutor) error.
type errStore struct{ err error }

func (e errStore) Create(context.Context, *Widget) (*Widget, error) { return nil, e.err }
func (e errStore) Get(context.Context, any) (*Widget, error)        { return nil, e.err }
func (e errStore) Update(context.Context, any, interlocutor.Patch, interlocutor.Filter) (*Widget, error) {
	return nil, e.err
}
func (e errStore) Delete(context.Context, any) (*Widget, error) { return nil, e.err }
func (e errStore) Find(context.Context, interlocutor.Filter, interlocutor.Page) ([]Widget, error) {
	return nil, e.err
}
