package model

import (
	"reflect"
	"testing"

	"github.com/google/uuid"
)

type base struct {
	CreatedBy string `json:"createdBy"`
}

type full struct {
	base
	ID       uuid.UUID `json:"id,omitempty" bson:"_id"`
	Name     string    `json:"name" validate:"required" description:"the name"`
	Skipped  string    `json:"-"`
	hidden   string
	NoTag    string
	Bsonless int               `json:"bsonless"`
	Labels   map[string]string `json:"labels"`
	Addr     *address          `json:"addr"`
	ETag     string            `json:"etag" interlocutor:"etag"`
}

type address struct {
	City string `json:"city"`
	Geo  geo    `json:"geo"`
}
type geo struct {
	Lat float64 `json:"lat"`
}

func TestFieldDiscovery(t *testing.T) {
	info := Of[full]()
	var names []string
	for _, f := range info.Fields {
		names = append(names, f.JSON)
	}
	want := []string{"createdBy", "id", "name", "NoTag", "bsonless", "labels", "addr", "etag"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("fields = %v, want %v (embedded flattened; json:\"-\", unexported skipped; untagged use Go name)", names, want)
	}
	if f, _ := info.Field("createdBy"); !reflect.DeepEqual(f.Index, []int{0, 0}) {
		t.Errorf("embedded field index = %v", f.Index)
	}
	if f, _ := info.Field("id"); f.Bson != "_id" {
		t.Errorf("explicit bson name lost: %q", f.Bson)
	}
	if f, _ := info.Field("bsonless"); f.Bson != "bsonless" {
		t.Errorf("bson fallback = %q, want lower-cased Go name", f.Bson)
	}
	if f, _ := info.Field("NoTag"); f.Bson != "notag" {
		t.Errorf("bson fallback = %q", f.Bson)
	}
	if f, _ := info.Field("name"); f.Validate != "required" || f.Desc != "the name" {
		t.Errorf("tags: %+v", f)
	}
	if info.ID.JSON != "id" || info.ETag == nil || info.ETag.JSON != "etag" {
		t.Errorf("id/etag: %v %v", info.ID, info.ETag)
	}
	if Of[full]() != info {
		t.Error("Of is not cached")
	}
}

func TestIDDiscovery(t *testing.T) {
	type tagged struct {
		Key  string `json:"key" interlocutor:"id"`
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if got := Of[tagged]().ID.JSON; got != "key" {
		t.Errorf("interlocutor:\"id\" must beat a field named id, got %q", got)
	}
	type fallback struct {
		ID string `json:"id"`
	}
	if got := Of[fallback]().ID.JSON; got != "id" {
		t.Errorf("json id fallback: %q", got)
	}
	type none struct {
		Name string `json:"name"`
	}
	defer func() {
		if recover() == nil {
			t.Error("a struct with no ID field should panic at registration")
		}
	}()
	Of[none]()
}

func TestNonStructPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("non-struct should panic")
		}
	}()
	Of[string]()
}

func TestResolve(t *testing.T) {
	info := Of[full]()
	for path, ok := range map[string]bool{
		"name":          true,
		"labels":        true,
		"labels.env":    true,  // free-form key under a map
		"labels.a.b":    false, // a string has no children
		"addr.city":     true,  // through a pointer to a struct
		"addr.geo.lat":  true,
		"addr.nope":     false,
		"nope":          false,
		"name.x":        false,
		"":              false,
		"labels.":       false,
		"labels..x":     false,
		".name":         false,
		"labels.$where": false,
		"$where":        false,
		"addr.$":        false,
		"labels.$[]":    false,
	} {
		if _, got := info.Resolve(path); got != ok {
			t.Errorf("Resolve(%q) = %v, want %v", path, got, ok)
		}
	}
	if typ, _ := info.Resolve("addr.geo.lat"); typ.Kind() != reflect.Float64 {
		t.Errorf("resolved type = %v", typ)
	}
}

func TestIDConversion(t *testing.T) {
	t.Run("uuid", func(t *testing.T) {
		info := Of[full]()
		u := uuid.New()
		v, err := info.ParseID(u.String())
		if err != nil || v != u {
			t.Fatalf("%v %v", v, err)
		}
		if _, err := info.ParseID("nope"); err == nil {
			t.Error("bad uuid accepted")
		}
		rec := &full{}
		rv := reflect.ValueOf(rec).Elem()
		if info.GetID(rv) != "" {
			t.Error("zero id should read as empty")
		}
		if !info.GenerateID(rv) || rec.ID == uuid.Nil {
			t.Error("uuid not generated")
		}
		first := rec.ID
		info.GenerateID(rv)
		if rec.ID != first {
			t.Error("GenerateID overwrote an existing id")
		}
		if info.GetID(rv) != first.String() {
			t.Error("GetID round trip")
		}
	})
	t.Run("string", func(t *testing.T) {
		type s struct {
			ID string `json:"id"`
		}
		info := Of[s]()
		rec := &s{}
		rv := reflect.ValueOf(rec).Elem()
		if !info.GenerateID(rv) || rec.ID == "" {
			t.Error("string id not generated")
		}
		if v, err := info.ParseID("abc"); err != nil || v != "abc" {
			t.Errorf("%v %v", v, err)
		}
	})
	t.Run("ints", func(t *testing.T) {
		type i struct {
			ID int64 `json:"id"`
		}
		type u struct {
			ID uint32 `json:"id"`
		}
		ii := Of[i]()
		if v, err := ii.ParseID("42"); err != nil || v != int64(42) {
			t.Errorf("%v %v", v, err)
		}
		if _, err := ii.ParseID("4x"); err == nil {
			t.Error("bad int accepted")
		}
		if v, err := Of[u]().ParseID("7"); err != nil || v != uint32(7) {
			t.Errorf("%v %v", v, err)
		}
		if _, err := Of[u]().ParseID("-1"); err == nil {
			t.Error("negative uint accepted")
		}
		rec := &i{}
		if ii.GenerateID(reflect.ValueOf(rec).Elem()) {
			t.Error("numeric ids are the store's job; GenerateID must report false")
		}
		rec.ID = 9
		if got := ii.GetID(reflect.ValueOf(rec).Elem()); got != "9" {
			t.Errorf("GetID = %q", got)
		}
	})
}

func TestETag(t *testing.T) {
	info := Of[full]()
	rec := &full{ETag: "abc"}
	if got := info.GetETag(reflect.ValueOf(rec).Elem()); got != "abc" {
		t.Errorf("etag = %q", got)
	}
	type noETag struct {
		ID string `json:"id"`
	}
	if got := Of[noETag]().GetETag(reflect.ValueOf(&noETag{}).Elem()); got != "" {
		t.Errorf("etag on a type without one: %q", got)
	}
	if a, b := NewETag(), NewETag(); a == b || a == "" {
		t.Error("NewETag must be unique and non-empty")
	}
}
