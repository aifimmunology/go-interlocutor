// Package memory provides an in-memory interlocutor.Store. It is meant for tests,
// demos and prototypes; it also serves as the reference implementation of the
// filter semantics other stores must match.
//
// Records are held as JSON, so only JSON-visible fields survive a round trip.
package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aifimmunology/go-interlocutor"
	"github.com/aifimmunology/go-interlocutor/internal/model"
)

// Store is a thread-safe in-memory Store[T].
type Store[T any] struct {
	info *model.Info

	mu    sync.RWMutex
	order []string
	docs  map[string][]byte
	seq   int64
}

// New returns an empty Store.
func New[T any]() *Store[T] {
	return &Store[T]{info: model.Of[T](), docs: map[string][]byte{}}
}

var (
	_ interlocutor.Store[struct {
		ID string `json:"id"`
	}] = (*Store[struct {
		ID string `json:"id"`
	}])(nil)
	_ interlocutor.Counter = (*Store[struct {
		ID string `json:"id"`
	}])(nil)
	_ interlocutor.Distincter = (*Store[struct {
		ID string `json:"id"`
	}])(nil)
)

func key(id any) string {
	if s, ok := id.(fmt.Stringer); ok {
		return s.String()
	}
	return fmt.Sprint(id)
}

func (s *Store[T]) decode(b []byte) (*T, error) {
	v := new(T)
	if err := json.Unmarshal(b, v); err != nil {
		return nil, err
	}
	return v, nil
}

func (s *Store[T]) Create(_ context.Context, v *T) (*T, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *v
	rv := reflect.ValueOf(&cp).Elem()
	if s.info.GetID(rv) == "" {
		if k := s.info.ID.Type.Kind(); k >= reflect.Int && k <= reflect.Uint64 {
			s.seq++
			_ = s.info.SetID(rv, strconv.FormatInt(s.seq, 10))
		}
	}
	id := s.info.GetID(rv)
	if id == "" {
		return nil, interlocutor.BadRequest("record has no id")
	}
	if _, dup := s.docs[id]; dup {
		return nil, interlocutor.Conflict("a record with id %s already exists", id)
	}
	b, err := json.Marshal(&cp)
	if err != nil {
		return nil, err
	}
	s.docs[id] = b
	s.order = append(s.order, id)
	return s.decode(b)
}

func (s *Store[T]) Get(_ context.Context, id any) (*T, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.docs[key(id)]
	if !ok {
		return nil, interlocutor.NotFound("no record with id %s", key(id))
	}
	return s.decode(b)
}

func (s *Store[T]) Update(_ context.Context, id any, patch interlocutor.Patch, cond interlocutor.Filter) (*T, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(id)
	b, ok := s.docs[k]
	if !ok {
		return nil, interlocutor.NotFound("no record with id %s", k)
	}
	doc, err := toMap(b)
	if err != nil {
		return nil, err
	}
	if cond != nil {
		match, err := matches(doc, cond, false)
		if err != nil {
			return nil, err
		}
		if !match {
			return nil, interlocutor.PreconditionFailed("update precondition failed for %s", k)
		}
	}
	for name, val := range patch {
		nv, err := normalize(val)
		if err != nil {
			return nil, err
		}
		doc[name] = nv
	}
	nb, _ := json.Marshal(doc)
	out, err := s.decode(nb)
	if err != nil {
		return nil, interlocutor.BadRequest("update produced an invalid record: %v", err)
	}
	nb, _ = json.Marshal(out)
	s.docs[k] = nb
	return s.decode(nb)
}

func (s *Store[T]) Delete(_ context.Context, id any) (*T, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(id)
	doc, ok := s.docs[k]
	if !ok {
		return nil, interlocutor.NotFound("no record with id %s", k)
	}
	out, err := s.decode(doc)
	if err != nil {
		return nil, err
	}
	delete(s.docs, k)
	for i, o := range s.order {
		if o == k {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	return out, nil
}

func (s *Store[T]) matching(filter interlocutor.Filter, ci bool) ([]map[string]any, error) {
	var out []map[string]any
	for _, id := range s.order {
		doc, err := toMap(s.docs[id])
		if err != nil {
			return nil, err
		}
		ok, err := matches(doc, filter, ci)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, doc)
		}
	}
	return out, nil
}

func (s *Store[T]) Find(_ context.Context, filter interlocutor.Filter, page interlocutor.Page) ([]T, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	docs, err := s.matching(filter, page.CaseInsensitive)
	if err != nil {
		return nil, err
	}
	if len(page.Sort) > 0 {
		sort.SliceStable(docs, func(i, j int) bool {
			for _, f := range page.Sort {
				desc := strings.HasPrefix(f, "-")
				f = strings.TrimPrefix(f, "-")
				c, _ := compare(lookup(docs[i], f), lookup(docs[j], f), page.CaseInsensitive)
				if c != 0 {
					return (c < 0) != desc
				}
			}
			return false
		})
	}
	if off := page.Offset(); off > 0 {
		if off >= len(docs) {
			docs = nil
		} else {
			docs = docs[off:]
		}
	}
	if lim := page.Limit(); lim > 0 && lim < len(docs) {
		docs = docs[:lim]
	}
	out := make([]T, 0, len(docs))
	for _, d := range docs {
		if len(page.Select) > 0 {
			proj := map[string]any{}
			for _, f := range page.Select {
				if v, ok := d[f]; ok {
					proj[f] = v
				}
			}
			d = proj
		}
		b, _ := json.Marshal(d)
		v, err := s.decode(b)
		if err != nil {
			return nil, err
		}
		out = append(out, *v)
	}
	return out, nil
}

func (s *Store[T]) Count(_ context.Context, filter interlocutor.Filter) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	docs, err := s.matching(filter, false)
	return int64(len(docs)), err
}

func (s *Store[T]) Distinct(_ context.Context, field string, filter interlocutor.Filter) ([]any, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	docs, err := s.matching(filter, false)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := []any{}
	for _, d := range docs {
		v := lookup(d, field)
		if v == nil {
			continue
		}
		vals := []any{v}
		if arr, ok := v.([]any); ok {
			vals = arr
		}
		for _, x := range vals {
			k, _ := json.Marshal(x)
			if !seen[string(k)] {
				seen[string(k)] = true
				out = append(out, x)
			}
		}
	}
	return out, nil
}

// ---- filter semantics ----

func toMap(b []byte) (map[string]any, error) {
	var m map[string]any
	err := json.Unmarshal(b, &m)
	return m, err
}

// normalize round-trips v through JSON so typed filter values (time.Time,
// uuid.UUID, int64...) compare against decoded documents.
func normalize(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	err = json.Unmarshal(b, &out)
	return out, err
}

func lookup(doc map[string]any, path string) any {
	var cur any = doc
	for _, seg := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[seg]
	}
	return cur
}

func matches(doc map[string]any, f interlocutor.Filter, ci bool) (bool, error) {
	for field, cond := range f {
		have := lookup(doc, field)
		ops, isOps := interlocutor.IsOperatorMap(cond)
		if !isOps {
			ops = map[string]any{interlocutor.OpEq: cond}
		}
		for op, want := range ops {
			ok, err := apply(op, have, want, ci)
			if err != nil {
				return false, err
			}
			if !ok {
				return false, nil
			}
		}
	}
	return true, nil
}

func apply(op string, have, want any, ci bool) (bool, error) {
	switch op {
	case interlocutor.OpIn, interlocutor.OpNin:
		list, ok := want.([]any)
		if !ok {
			return false, interlocutor.BadRequest("%s needs a list", op)
		}
		hit := false
		for _, w := range list {
			nw, err := normalize(w)
			if err != nil {
				return false, err
			}
			if anyEqual(have, nw, ci) {
				hit = true
				break
			}
		}
		return hit == (op == interlocutor.OpIn), nil
	}
	nw, err := normalize(want)
	if err != nil {
		return false, err
	}
	switch op {
	case interlocutor.OpEq:
		return anyEqual(have, nw, ci), nil
	case interlocutor.OpNe:
		return !anyEqual(have, nw, ci), nil
	}
	c, ok := compare(have, nw, ci)
	if !ok {
		return false, nil
	}
	switch op {
	case interlocutor.OpGt:
		return c > 0, nil
	case interlocutor.OpGte:
		return c >= 0, nil
	case interlocutor.OpLt:
		return c < 0, nil
	case interlocutor.OpLte:
		return c <= 0, nil
	}
	return false, interlocutor.BadRequest("unsupported operator %q", op)
}

// anyEqual: equality, where an array field "equals" a value if it contains it.
func anyEqual(have, want any, ci bool) bool {
	if arr, ok := have.([]any); ok {
		if _, wantArr := want.([]any); !wantArr {
			for _, e := range arr {
				if anyEqual(e, want, ci) {
					return true
				}
			}
			return false
		}
	}
	if have == nil || want == nil {
		return have == nil && want == nil
	}
	if c, ok := compare(have, want, ci); ok {
		return c == 0
	}
	return reflect.DeepEqual(have, want)
}

func compare(a, b any, ci bool) (int, bool) {
	switch x := a.(type) {
	case float64:
		y, ok := b.(float64)
		if !ok {
			return 0, false
		}
		switch {
		case x < y:
			return -1, true
		case x > y:
			return 1, true
		}
		return 0, true
	case string:
		y, ok := b.(string)
		if !ok {
			return 0, false
		}
		if tx, e1 := time.Parse(time.RFC3339Nano, x); e1 == nil {
			if ty, e2 := time.Parse(time.RFC3339Nano, y); e2 == nil {
				return tx.Compare(ty), true
			}
		}
		if ci {
			x, y = strings.ToLower(x), strings.ToLower(y)
		}
		return strings.Compare(x, y), true
	case bool:
		y, ok := b.(bool)
		if !ok {
			return 0, false
		}
		if x == y {
			return 0, true
		}
		if !x {
			return -1, true
		}
		return 1, true
	case nil:
		if b == nil {
			return 0, true
		}
		return -1, true
	}
	if b == nil {
		return 1, true
	}
	return 0, false
}
