package schema

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
)

type node struct {
	ID       uuid.UUID         `json:"id"`
	Name     string            `json:"name" validate:"required,woco" description:"the name"`
	Count    int               `json:"count"`
	Big      int64             `json:"big"`
	Score    float64           `json:"score"`
	On       bool              `json:"on"`
	When     time.Time         `json:"when"`
	Tags     []string          `json:"tags"`
	Raw      []byte            `json:"raw"`
	Labels   map[string]string `json:"labels"`
	Any      any               `json:"any"`
	Parent   *node             `json:"parent"` // self-reference must not recurse forever
	Children []node            `json:"children"`
	Addr     address           `json:"addr"`
	Opt      *address          `json:"opt" description:"optional address"`
	Skip     string            `json:"-"`
}

type address struct {
	City string `json:"city" validate:"required"`
}

func TestStructSchema(t *testing.T) {
	sp := NewSpec("t", "1")
	ref := sp.Ref(reflect.TypeFor[node]())
	if ref["$ref"] != "#/components/schemas/node" {
		t.Fatalf("ref = %v", ref)
	}
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]map[string]any `json:"properties"`
				Required   []string                  `json:"required"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(sp.JSON(), &doc); err != nil {
		t.Fatal(err)
	}
	n, ok := doc.Components.Schemas["node"]
	if !ok {
		t.Fatalf("node schema missing: %s", sp.JSON())
	}
	if _, ok := doc.Components.Schemas["address"]; !ok {
		t.Error("nested struct should be its own component")
	}
	if _, has := n.Properties["Skip"]; has {
		t.Error("json:\"-\" field leaked")
	}
	for name, want := range map[string]map[string]any{
		"id":    {"type": "string", "format": "uuid"},
		"count": {"type": "integer", "format": "int32"},
		"big":   {"type": "integer", "format": "int64"},
		"score": {"type": "number"},
		"on":    {"type": "boolean"},
		"when":  {"type": "string", "format": "date-time"},
		"raw":   {"type": "string", "format": "byte"},
		"any":   {},
	} {
		got := n.Properties[name]
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s: %s = %v, want %v (schema %v)", name, k, got[k], v, got)
			}
		}
		if len(want) == 0 && len(got) != 0 {
			t.Errorf("%s: any should have an empty schema, got %v", name, got)
		}
	}
	if tags := n.Properties["tags"]; tags["type"] != "array" || tags["items"].(map[string]any)["type"] != "string" {
		t.Errorf("tags: %v", tags)
	}
	if labels := n.Properties["labels"]; labels["type"] != "object" || labels["additionalProperties"].(map[string]any)["type"] != "string" {
		t.Errorf("labels: %v", labels)
	}
	if p := n.Properties["parent"]; p["$ref"] != "#/components/schemas/node" {
		t.Errorf("recursive ref: %v", p)
	}
	if c := n.Properties["children"]; c["items"].(map[string]any)["$ref"] != "#/components/schemas/node" {
		t.Errorf("children: %v", c)
	}
	if name := n.Properties["name"]; name["description"] != "the name" || name["x-write-once"] != true {
		t.Errorf("name: %v", name)
	}
	if opt := n.Properties["opt"]; opt["description"] != "optional address" || opt["allOf"] == nil {
		t.Errorf("a described $ref must be wrapped so the description survives: %v", opt)
	}
	if len(n.Required) != 1 || n.Required[0] != "name" {
		t.Errorf("required = %v", n.Required)
	}
}

func TestInlineAndOperations(t *testing.T) {
	sp := NewSpec("My API", "2.0")
	if got := sp.Inline(reflect.TypeFor[address]()); got["type"] != "object" {
		t.Errorf("inline struct: %v", got)
	}
	if got := sp.Inline(reflect.TypeFor[uuid.UUID]()); got["format"] != "uuid" {
		t.Errorf("inline uuid: %v", got)
	}
	sp.AddOperation("/x", "GET", map[string]any{"summary": "s"})
	sp.AddOperation("/x", "post", map[string]any{"summary": "p"})
	var doc map[string]any
	if err := json.Unmarshal(sp.JSON(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc["openapi"] != "3.0.3" || doc["info"].(map[string]any)["title"] != "My API" {
		t.Errorf("header: %v", doc)
	}
	x := doc["paths"].(map[string]any)["/x"].(map[string]any)
	if x["get"] == nil || x["post"] == nil {
		t.Errorf("methods must be lower-cased: %v", x)
	}
}
