// Package schema builds a small OpenAPI 3.0 document from Go types.
package schema

import (
	"encoding"
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aifimmunology/go-interlocutor/internal/model"
)

// Spec accumulates paths and component schemas.
type Spec struct {
	Title, Version string

	mu      sync.Mutex
	paths   map[string]map[string]any
	schemas map[string]any
}

// NewSpec returns an empty Spec.
func NewSpec(title, version string) *Spec {
	return &Spec{Title: title, Version: version, paths: map[string]map[string]any{}, schemas: map[string]any{}}
}

// AddOperation records an operation under path/method (lower-case method).
func (s *Spec) AddOperation(path, method string, op map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.paths[path] == nil {
		s.paths[path] = map[string]any{}
	}
	s.paths[path][strings.ToLower(method)] = op
}

// AddSchema registers a hand-written component schema.
func (s *Spec) AddSchema(name string, sch map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.schemas[name] = sch
}

// Ref registers t as a component schema and returns a $ref to it.
func (s *Spec) Ref(t reflect.Type) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.typeSchema(t, true)
}

// Inline returns the (inline) schema for t, for use as a parameter schema.
func (s *Spec) Inline(t reflect.Type) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.typeSchema(t, false)
}

var (
	timeType = reflect.TypeFor[time.Time]()
	textMar  = reflect.TypeFor[encoding.TextMarshaler]()
	jsonMar  = reflect.TypeFor[json.Marshaler]()
)

func (s *Spec) typeSchema(t reflect.Type, ref bool) map[string]any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case t == timeType:
		return map[string]any{"type": "string", "format": "date-time"}
	case t.Kind() == reflect.Array && t.Len() == 16 && t.Implements(textMar):
		return map[string]any{"type": "string", "format": "uuid"}
	case t.Implements(textMar) && t.Kind() != reflect.Struct:
		return map[string]any{"type": "string"}
	case t.Implements(jsonMar):
		return map[string]any{}
	}
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32:
		return map[string]any{"type": "integer", "format": "int32"}
	case reflect.Int64, reflect.Uint64:
		return map[string]any{"type": "integer", "format": "int64"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return map[string]any{"type": "string", "format": "byte"}
		}
		return map[string]any{"type": "array", "items": s.typeSchema(t.Elem(), ref)}
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": s.typeSchema(t.Elem(), ref)}
	case reflect.Struct:
		name := t.Name()
		if ref && name != "" {
			if _, ok := s.schemas[name]; !ok {
				s.schemas[name] = map[string]any{} // placeholder stops recursion
				s.schemas[name] = s.structSchema(t)
			}
			return map[string]any{"$ref": "#/components/schemas/" + name}
		}
		return s.structSchema(t)
	}
	return map[string]any{}
}

func (s *Spec) structSchema(t reflect.Type) map[string]any {
	info := model.OfTypeNoID(t)
	props := map[string]any{}
	var required []string
	for _, f := range info.Fields {
		p := s.typeSchema(f.Type, true)
		if f.Desc != "" {
			if _, isRef := p["$ref"]; isRef {
				p = map[string]any{"allOf": []any{p}, "description": f.Desc}
			} else {
				p["description"] = f.Desc
			}
		}
		props[f.JSON] = p
		for _, k := range strings.Split(f.Validate, ",") {
			switch strings.TrimSpace(k) {
			case "required":
				required = append(required, f.JSON)
			case "woco":
				if m, ok := p["allOf"]; ok {
					_ = m
				} else {
					p["x-write-once"] = true
				}
			}
		}
	}
	out := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

// JSON renders the document.
func (s *Spec) JSON() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	paths := map[string]any{}
	keys := make([]string, 0, len(s.paths))
	for k := range s.paths {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		paths[k] = s.paths[k]
	}
	doc := map[string]any{
		"openapi":    "3.0.3",
		"info":       map[string]any{"title": s.Title, "version": s.Version},
		"paths":      paths,
		"components": map[string]any{"schemas": s.schemas},
	}
	b, _ := json.MarshalIndent(doc, "", "  ")
	return b
}
