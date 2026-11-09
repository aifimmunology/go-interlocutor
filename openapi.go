package interlocutor

import (
	"reflect"

	"github.com/aifimmunology/go-interlocutor/internal/schema"
)

type m = map[string]any

func jsonContent(s m) m { return m{"application/json": m{"schema": s}} }

func errResp(desc string) m {
	return m{"description": desc, "content": jsonContent(m{"$ref": "#/components/schemas/Error"})}
}

// document registers this resource's operations in the router's OpenAPI doc.
func (r *Resource[T]) document(rt *Router) {
	sp := rt.spec
	sp.AddSchema("Error", m{"type": "object", "properties": m{
		"code": m{"type": "string"}, "message": m{"type": "string"}}})
	rec := sp.Ref(r.info.Type)
	list := m{"type": "array", "items": rec}
	base := "/" + r.path
	tag := []string{r.path}
	idParam := m{"name": "id", "in": "path", "required": true, "schema": sp.Inline(r.info.ID.Type)}

	listParams := []any{}
	for _, p := range listQueryParams(sp) {
		listParams = append(listParams, p)
	}
	for _, f := range r.info.Fields {
		listParams = append(listParams, m{"name": f.JSON, "in": "query", "description": "Filter: " + f.JSON + " equals", "schema": sp.Inline(f.Type)})
	}

	add := func(op Operation, path, method string, o m) {
		if r.forbid[op] {
			return
		}
		o["tags"] = tag
		o["operationId"] = string(op) + "_" + r.path
		sp.AddOperation(path, method, o)
	}
	add(OpList, base, "get", m{"summary": "List " + r.path, "parameters": listParams,
		"responses": m{"200": m{"description": "OK", "content": jsonContent(list)}, "400": errResp("Bad request")}})
	add(OpCreate, base, "post", m{"summary": "Create a record",
		"requestBody": m{"required": true, "content": jsonContent(rec)},
		"responses":   m{"201": m{"description": "Created", "content": jsonContent(rec)}, "400": errResp("Bad request"), "422": errResp("Validation failed")}})
	add(OpGet, base+"/{id}", "get", m{"summary": "Get a record", "parameters": []any{idParam,
		m{"name": "If-None-Match", "in": "header", "schema": m{"type": "string"}}},
		"responses": m{"200": m{"description": "OK", "content": jsonContent(rec)}, "304": m{"description": "Not modified"}, "404": errResp("Not found")}})
	add(OpUpdate, base+"/{id}", "put", m{"summary": "Update fields of a record (sparse)", "parameters": []any{idParam,
		m{"name": "If-Match", "in": "header", "schema": m{"type": "string"}}},
		"requestBody": m{"required": true, "content": jsonContent(rec)},
		"responses":   m{"200": m{"description": "OK", "content": jsonContent(rec)}, "404": errResp("Not found"), "412": errResp("Precondition failed")}})
	add(OpDelete, base+"/{id}", "delete", m{"summary": "Delete a record", "parameters": []any{idParam},
		"responses": m{"204": m{"description": "Deleted"}, "404": errResp("Not found")}})
	add(OpQuery, base+"/"+r.queryPath, "post", m{"summary": "Query with a structured filter", "parameters": listQueryParams(sp),
		"requestBody": m{"content": jsonContent(m{"type": "object", "properties": m{"filter": m{"type": "object",
			"description": "field -> value, or field -> {$eq,$ne,$gt,$gte,$lt,$lte,$in,$nin}"}}})},
		"responses": m{"200": m{"description": "OK", "content": jsonContent(list)}, "400": errResp("Bad request")}})
}

func listQueryParams(sp *schema.Spec) []any {
	s := func(t reflect.Type) m { return sp.Inline(t) }
	str, i, b := reflect.TypeFor[string](), reflect.TypeFor[int](), reflect.TypeFor[bool]()
	q := func(name, desc string, t reflect.Type) m {
		return m{"name": name, "in": "query", "description": desc, "schema": s(t)}
	}
	arr := func(name, desc string) m {
		return m{"name": name, "in": "query", "description": desc, "schema": m{"type": "array", "items": m{"type": "string"}}, "explode": true}
	}
	return []any{
		q(ParamIndex, "Extra offset within the page", i),
		q(ParamPageSize, "Number of items to return", i),
		q(ParamPageNumber, "1-based page number", i),
		arr(ParamSort, "Field(s) to sort by; prefix with - for descending"),
		q(ParamCaseInsensitive, "Compare and sort strings ignoring case", b),
		q(ParamCount, "Return only {\"count\": n}", b),
		q(ParamDistinctField, "Return the distinct values of this field", str),
		q(ParamFieldNames, "Return the list of field names", b),
		arr(ParamSelect, "Fields to include in the response"),
	}
}
