// Package storetest is a conformance suite for interlocutor.Store implementations.
// Run it from your store's tests:
//
//	storetest.Run(t, func(t *testing.T) interlocutor.Store[storetest.Item] { return mystore.New[storetest.Item](...) })
//
// The factory must return an empty, isolated store each call.
package storetest

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/aifimmunology/go-interlocutor"
)

// Note for SQL stores: records used with MySQL in strict mode need non-zero
// time.Time values (or *time.Time / NULL-able columns); a zero time is sent as
// '0000-00-00' and rejected. Fixtures here always set Created.

// Item is the record type the suite exercises. It carries tags for every
// built-in store (JSON for the wire, bson for Mongo, gorm for SQL).
type Item struct {
	ID       string    `json:"id" bson:"_id" gorm:"primaryKey" interlocutor:"id"`
	Name     string    `json:"name" bson:"name" validate:"required"`
	Quantity int       `json:"quantity" bson:"quantity"`
	Price    float64   `json:"price" bson:"price"`
	Active   bool      `json:"active" bson:"active"`
	Created  time.Time `json:"created" bson:"created"`
	ETag     string    `json:"etag" bson:"etag" interlocutor:"etag"`
}

// Run executes the suite.
func Run(t *testing.T, newStore func(t *testing.T) interlocutor.Store[Item]) {
	ctx := context.Background()
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	seed := func(t *testing.T) interlocutor.Store[Item] {
		s := newStore(t)
		for i, it := range []Item{
			{ID: "a", Name: "apple", Quantity: 5, Price: 1.5, Active: true, Created: base},
			{ID: "b", Name: "Banana", Quantity: 10, Price: 0.25, Active: false, Created: base.Add(24 * time.Hour)},
			{ID: "c", Name: "cherry", Quantity: 10, Price: 9, Active: true, Created: base.Add(48 * time.Hour)},
			{ID: "d", Name: "date", Quantity: 20, Price: 4, Active: true, Created: base.Add(72 * time.Hour)},
		} {
			if _, err := s.Create(ctx, &it); err != nil {
				t.Fatalf("seed %d: %v", i, err)
			}
		}
		return s
	}
	mustCreate := func(t *testing.T, s interlocutor.Store[Item], it *Item) {
		t.Helper()
		if _, err := s.Create(ctx, it); err != nil {
			t.Fatalf("setup create: %v", err)
		}
	}
	ids := func(items []Item) string {
		out := ""
		for _, i := range items {
			out += i.ID
		}
		return out
	}
	find := func(t *testing.T, s interlocutor.Store[Item], f interlocutor.Filter, p interlocutor.Page) string {
		t.Helper()
		items, err := s.Find(ctx, f, p)
		if err != nil {
			t.Fatal(err)
		}
		return ids(items)
	}
	wantKind := func(t *testing.T, err error, k interlocutor.Kind) {
		t.Helper()
		var pe *interlocutor.Error
		if !errors.As(err, &pe) || pe.Kind != k {
			t.Fatalf("want error kind %v, got %v", k, err)
		}
	}

	t.Run("CreateGet", func(t *testing.T) {
		s := newStore(t)
		got, err := s.Create(ctx, &Item{ID: "x", Name: "n", Quantity: 3, Created: base})
		if err != nil {
			t.Fatal(err)
		}
		if got.ID != "x" || got.Name != "n" || got.Quantity != 3 || !got.Created.Equal(base) {
			t.Fatalf("create returned %+v", got)
		}
		got, err = s.Get(ctx, "x")
		if err != nil || got.Name != "n" {
			t.Fatalf("get: %+v %v", got, err)
		}
	})
	t.Run("GetNotFound", func(t *testing.T) {
		_, err := newStore(t).Get(ctx, "nope")
		wantKind(t, err, interlocutor.KindNotFound)
	})
	t.Run("CreateDuplicateIsConflict", func(t *testing.T) {
		s := newStore(t)
		mustCreate(t, s, &Item{ID: "x", Name: "n", Created: base})
		_, err := s.Create(ctx, &Item{ID: "x", Name: "n", Created: base})
		wantKind(t, err, interlocutor.KindConflict)
	})
	t.Run("UpdateWritesZeroValues", func(t *testing.T) {
		s := seed(t)
		got, err := s.Update(ctx, "a", interlocutor.Patch{"quantity": 0, "active": false, "name": "apricot"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got.Quantity != 0 || got.Active || got.Name != "apricot" || got.Price != 1.5 {
			t.Fatalf("update result %+v", got)
		}
		again, _ := s.Get(ctx, "a")
		if again.Quantity != 0 || again.Active || again.Name != "apricot" || again.Price != 1.5 {
			t.Fatalf("not persisted: %+v", again)
		}
	})
	t.Run("UpdateNotFound", func(t *testing.T) {
		_, err := newStore(t).Update(ctx, "nope", interlocutor.Patch{"name": "x"}, nil)
		wantKind(t, err, interlocutor.KindNotFound)
	})
	t.Run("UpdateCondition", func(t *testing.T) {
		s := newStore(t)
		mustCreate(t, s, &Item{ID: "x", Name: "n", ETag: "v1", Created: base})
		_, err := s.Update(ctx, "x", interlocutor.Patch{"name": "m", "etag": "v2"},
			interlocutor.Filter{"etag": map[string]any{interlocutor.OpIn: []any{"stale", "older"}}})
		wantKind(t, err, interlocutor.KindPreconditionFailed)
		got, _ := s.Get(ctx, "x")
		if got.Name != "n" {
			t.Fatalf("failed conditional update changed the record: %+v", got)
		}
		got, err = s.Update(ctx, "x", interlocutor.Patch{"name": "m", "etag": "v2"},
			interlocutor.Filter{"etag": map[string]any{interlocutor.OpIn: []any{"v1"}}})
		if err != nil || got.Name != "m" || got.ETag != "v2" {
			t.Fatalf("conditional update: %+v %v", got, err)
		}
	})
	t.Run("Delete", func(t *testing.T) {
		s := seed(t)
		want, err := s.Get(ctx, "a")
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.Delete(ctx, "a")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Delete returned %+v, want the record as stored %+v", got, want)
		}
		_, err = s.Get(ctx, "a")
		wantKind(t, err, interlocutor.KindNotFound)
		_, err = s.Delete(ctx, "a")
		wantKind(t, err, interlocutor.KindNotFound)
	})
	t.Run("DeleteConcurrent", func(t *testing.T) {
		// Atomic delete: of many racing deleters exactly one gets the record.
		s := seed(t)
		const n = 8
		results := make(chan error, n)
		for i := 0; i < n; i++ {
			go func() { _, err := s.Delete(ctx, "b"); results <- err }()
		}
		wins := 0
		for i := 0; i < n; i++ {
			if err := <-results; err == nil {
				wins++
			} else if !interlocutor.IsNotFound(err) {
				t.Errorf("unexpected error: %v", err)
			}
		}
		if wins != 1 {
			t.Fatalf("%d deletes succeeded, want exactly 1", wins)
		}
	})
	t.Run("FindAll", func(t *testing.T) {
		if got := find(t, seed(t), nil, interlocutor.Page{Sort: []string{"name"}}); got != "bacd" && got != "abcd" {
			// byte-order vs case-insensitive collation both acceptable here
			t.Fatalf("got %s", got)
		}
	})
	t.Run("FindEquality", func(t *testing.T) {
		s := seed(t)
		for name, tc := range map[string]struct {
			f    interlocutor.Filter
			want string
		}{
			"string": {interlocutor.Filter{"name": "cherry"}, "c"},
			"int":    {interlocutor.Filter{"quantity": 10}, "bc"},
			"bool":   {interlocutor.Filter{"active": false}, "b"},
			"float":  {interlocutor.Filter{"price": 4.0}, "d"},
			"time":   {interlocutor.Filter{"created": base.Add(48 * time.Hour)}, "c"},
			"multi":  {interlocutor.Filter{"quantity": 10, "active": true}, "c"},
			"none":   {interlocutor.Filter{"name": "zzz"}, ""},
		} {
			t.Run(name, func(t *testing.T) {
				if got := find(t, s, tc.f, interlocutor.Page{Sort: []string{"id"}}); got != tc.want {
					t.Fatalf("got %q want %q", got, tc.want)
				}
			})
		}
	})
	t.Run("FindOperators", func(t *testing.T) {
		s := seed(t)
		op := func(k string, v any) interlocutor.Filter {
			return interlocutor.Filter{"quantity": map[string]any{k: v}}
		}
		for name, tc := range map[string]struct {
			f    interlocutor.Filter
			want string
		}{
			"gt":    {op(interlocutor.OpGt, 5), "bcd"},
			"gte":   {op(interlocutor.OpGte, 10), "bcd"},
			"lt":    {op(interlocutor.OpLt, 10), "a"},
			"lte":   {op(interlocutor.OpLte, 10), "abc"},
			"ne":    {op(interlocutor.OpNe, 10), "ad"},
			"in":    {op(interlocutor.OpIn, []any{5, 20}), "ad"},
			"nin":   {op(interlocutor.OpNin, []any{5, 20}), "bc"},
			"range": {interlocutor.Filter{"quantity": map[string]any{interlocutor.OpGt: 5, interlocutor.OpLt: 20}}, "bc"},
			"time":  {interlocutor.Filter{"created": map[string]any{interlocutor.OpGte: base.Add(48 * time.Hour)}}, "cd"},
		} {
			t.Run(name, func(t *testing.T) {
				if got := find(t, s, tc.f, interlocutor.Page{Sort: []string{"id"}}); got != tc.want {
					t.Fatalf("got %q want %q", got, tc.want)
				}
			})
		}
	})
	t.Run("Sort", func(t *testing.T) {
		s := seed(t)
		if got := find(t, s, nil, interlocutor.Page{Sort: []string{"id"}}); got != "abcd" {
			t.Fatalf("asc %s", got)
		}
		if got := find(t, s, nil, interlocutor.Page{Sort: []string{"-id"}}); got != "dcba" {
			t.Fatalf("desc %s", got)
		}
		if got := find(t, s, nil, interlocutor.Page{Sort: []string{"-quantity", "id"}}); got != "dbca" {
			t.Fatalf("multi %s", got)
		}
	})
	t.Run("SortCaseInsensitive", func(t *testing.T) {
		if got := find(t, seed(t), nil, interlocutor.Page{Sort: []string{"name"}, CaseInsensitive: true}); got != "abcd" {
			t.Fatalf("got %s want abcd (apple Banana cherry date)", got)
		}
	})
	t.Run("Paging", func(t *testing.T) {
		s := seed(t)
		sort := []string{"id"}
		for name, tc := range map[string]struct {
			p    interlocutor.Page
			want string
		}{
			"first":  {interlocutor.Page{PageSize: 2, PageNumber: 1, Sort: sort}, "ab"},
			"second": {interlocutor.Page{PageSize: 2, PageNumber: 2, Sort: sort}, "cd"},
			"past":   {interlocutor.Page{PageSize: 2, PageNumber: 3, Sort: sort}, ""},
			"limit":  {interlocutor.Page{PageSize: 3, Sort: sort}, "abc"},
			"index":  {interlocutor.Page{PageSize: 2, Index: 1, Sort: sort}, "bc"},
		} {
			t.Run(name, func(t *testing.T) {
				if got := find(t, s, nil, tc.p); got != tc.want {
					t.Fatalf("got %q want %q", got, tc.want)
				}
			})
		}
	})
	t.Run("Select", func(t *testing.T) {
		items, err := seed(t).Find(ctx, interlocutor.Filter{"id": "a"}, interlocutor.Page{Select: []string{"id", "name"}})
		if err != nil || len(items) != 1 {
			t.Fatalf("%v %v", items, err)
		}
		if it := items[0]; it.ID != "a" || it.Name != "apple" || it.Quantity != 0 || it.Price != 0 {
			t.Fatalf("projection leaked fields: %+v", it)
		}
	})
	t.Run("Count", func(t *testing.T) {
		c, ok := seed(t).(interlocutor.Counter)
		if !ok {
			t.Skip("store does not implement Counter")
		}
		n, err := c.Count(ctx, interlocutor.Filter{"active": true})
		if err != nil || n != 3 {
			t.Fatalf("count = %d, %v", n, err)
		}
	})
	t.Run("Distinct", func(t *testing.T) {
		d, ok := seed(t).(interlocutor.Distincter)
		if !ok {
			t.Skip("store does not implement Distincter")
		}
		vals, err := d.Distinct(ctx, "quantity", nil)
		if err != nil || len(vals) != 3 {
			t.Fatalf("distinct = %v, %v", vals, err)
		}
	})
}
