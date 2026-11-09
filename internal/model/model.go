// Package model inspects a record type once and caches what interlocutor needs to
// know about it: JSON field names, the ID field, the ETag field, and the
// validate tags.
package model

import (
	"encoding"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"github.com/google/uuid"
)

// Field describes one JSON-visible field of a record.
type Field struct {
	JSON     string       // name on the wire
	GoName   string       // Go field name
	Bson     string       // name for BSON (tag, or lower-cased Go name)
	Type     reflect.Type // field type
	Index    []int        // index path (handles embedded structs)
	Validate string       // raw `validate` tag
	Desc     string       // `description` tag
	Tag      reflect.StructTag
}

// Info is the cached description of a record type.
type Info struct {
	Type   reflect.Type // the struct type (never a pointer)
	Fields []*Field     // in declaration order
	ID     *Field
	ETag   *Field // nil when the type has no `interlocutor:"etag"` field
	byJSON map[string]*Field
}

var cache sync.Map // reflect.Type -> *Info

// Of returns the Info for T, which must be a struct type.
func Of[T any]() *Info {
	return OfType(reflect.TypeFor[T]())
}

// OfType is Of for a reflect.Type. It panics if t is not a struct, since that
// is a programming error caught at route-registration time.
func OfType(t reflect.Type) *Info {
	if v, ok := cache.Load(t); ok {
		return v.(*Info)
	}
	if t.Kind() != reflect.Struct {
		panic(fmt.Sprintf("interlocutor: record type must be a struct, got %s", t))
	}
	info := &Info{Type: t, byJSON: map[string]*Field{}}
	collect(info, t, nil)
	for _, f := range info.Fields {
		info.byJSON[f.JSON] = f
		switch tagValue(f, "interlocutor") {
		case "id":
			info.ID = f
		case "etag":
			info.ETag = f
		}
	}
	if info.ID == nil {
		info.ID = info.byJSON["id"]
	}
	if info.ID == nil {
		panic(fmt.Sprintf("interlocutor: %s has no ID field; add `interlocutor:\"id\"` to one field (or name it ID with json:\"id\")", t))
	}
	v, _ := cache.LoadOrStore(t, info)
	return v.(*Info)
}

func tagValue(f *Field, key string) string { return f.Tag.Get(key) }

func collect(info *Info, t reflect.Type, prefix []int) {
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		idx := append(append([]int{}, prefix...), i)
		jt := sf.Tag.Get("json")
		if sf.Anonymous && jt == "" {
			et := sf.Type
			if et.Kind() == reflect.Struct {
				collect(info, et, idx)
			}
			continue
		}
		if !sf.IsExported() || jt == "-" {
			continue
		}
		name := strings.Split(jt, ",")[0]
		if name == "" {
			name = sf.Name
		}
		bson := strings.Split(sf.Tag.Get("bson"), ",")[0]
		if bson == "" || bson == "-" {
			bson = strings.ToLower(sf.Name)
		}
		f := &Field{
			JSON: name, GoName: sf.Name, Bson: bson, Type: sf.Type, Index: idx,
			Validate: sf.Tag.Get("validate"), Desc: sf.Tag.Get("description"),
			Tag: sf.Tag,
		}
		info.Fields = append(info.Fields, f)
	}
}

// Field looks a field up by its JSON name.
func (i *Info) Field(json string) (*Field, bool) {
	f, ok := i.byJSON[json]
	return f, ok
}

// Names returns the JSON names of all fields.
func (i *Info) Names() []string {
	out := make([]string, len(i.Fields))
	for n, f := range i.Fields {
		out[n] = f.JSON
	}
	return out
}

// Resolve walks a (possibly dotted) JSON path such as "address.city" or
// "labels.env" and returns the type found at the end. The first segment must
// be a real field. Beneath a map the remaining segments are free-form keys;
// beneath a struct they must be fields.
func (i *Info) Resolve(path string) (reflect.Type, bool) {
	segs := strings.Split(path, ".")
	for _, seg := range segs {
		// empty segments and "$"-prefixed ones (positional/operator syntax)
		// are never field names, even beneath a free-form map
		if seg == "" || strings.HasPrefix(seg, "$") {
			return nil, false
		}
	}
	f, ok := i.byJSON[segs[0]]
	if !ok {
		return nil, false
	}
	t := f.Type
	for _, s := range segs[1:] {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		switch t.Kind() {
		case reflect.Map:
			t = t.Elem()
		case reflect.Struct:
			sub := OfTypeNoID(t)
			sf, ok := sub.byJSON[s]
			if !ok {
				return nil, false
			}
			t = sf.Type
		default:
			return nil, false
		}
	}
	return t, true
}

// OfTypeNoID describes a nested struct, which need not have an ID field.
func OfTypeNoID(t reflect.Type) *Info {
	info := &Info{Type: t, byJSON: map[string]*Field{}}
	collect(info, t, nil)
	for _, f := range info.Fields {
		info.byJSON[f.JSON] = f
	}
	return info
}

// GetID returns the record's ID as a string ("" when unset).
func (i *Info) GetID(v reflect.Value) string {
	fv := v.FieldByIndex(i.ID.Index)
	if fv.IsZero() {
		return ""
	}
	switch {
	case fv.Kind() == reflect.String:
		return fv.String()
	case fv.CanAddr() && fv.Addr().Type().Implements(textMarshaler):
		b, _ := fv.Addr().Interface().(encoding.TextMarshaler).MarshalText()
		return string(b)
	case fv.Type().Implements(textMarshaler):
		b, _ := fv.Interface().(encoding.TextMarshaler).MarshalText()
		return string(b)
	}
	return fmt.Sprint(fv.Interface())
}

// SetID sets the record's ID from its string form.
func (i *Info) SetID(v reflect.Value, id string) error {
	val, err := i.ParseID(id)
	if err != nil {
		return err
	}
	v.FieldByIndex(i.ID.Index).Set(reflect.ValueOf(val))
	return nil
}

var (
	textMarshaler   = reflect.TypeFor[encoding.TextMarshaler]()
	textUnmarshaler = reflect.TypeFor[encoding.TextUnmarshaler]()
)

// ParseID converts the string form of an ID (from a URL) to the field's Go
// type, so stores can use it in queries.
func (i *Info) ParseID(id string) (any, error) {
	t := i.ID.Type
	out := reflect.New(t).Elem()
	switch {
	case t.Kind() == reflect.String:
		out.SetString(id)
	case reflect.PointerTo(t).Implements(textUnmarshaler):
		if err := out.Addr().Interface().(encoding.TextUnmarshaler).UnmarshalText([]byte(id)); err != nil {
			return nil, err
		}
	case t.Kind() >= reflect.Int && t.Kind() <= reflect.Int64:
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return nil, err
		}
		out.SetInt(n)
	case t.Kind() >= reflect.Uint && t.Kind() <= reflect.Uint64:
		n, err := strconv.ParseUint(id, 10, 64)
		if err != nil {
			return nil, err
		}
		out.SetUint(n)
	default:
		return nil, fmt.Errorf("unsupported ID type %s", t)
	}
	return out.Interface(), nil
}

// GenerateID fills an empty ID with a new UUID when the ID type allows it
// (string or uuid.UUID-like). It reports whether the ID is now set; numeric
// IDs are left for the store (e.g. auto-increment).
func (i *Info) GenerateID(v reflect.Value) bool {
	if i.GetID(v) != "" {
		return true
	}
	t := i.ID.Type
	if t.Kind() == reflect.String || reflect.PointerTo(t).Implements(textUnmarshaler) && t.Kind() == reflect.Array && t.Len() == 16 {
		return i.SetID(v, uuid.NewString()) == nil
	}
	return false
}

// GetETag returns the ETag field's value ("" if none).
func (i *Info) GetETag(v reflect.Value) string {
	if i.ETag == nil {
		return ""
	}
	fv := v.FieldByIndex(i.ETag.Index)
	if fv.Kind() == reflect.String {
		return fv.String()
	}
	return ""
}

// NewETag returns a fresh ETag value.
func NewETag() string { return uuid.NewString() }
