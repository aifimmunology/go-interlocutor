package interlocutor

import (
	"encoding"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"github.com/aifimmunology/go-interlocutor/internal/model"
)

// Reserved query parameter names. Any other parameter on a list request is a
// field filter.
const (
	ParamIndex           = "index"
	ParamPageSize        = "page_size"
	ParamPageNumber      = "page_number"
	ParamSort            = "_sort"
	ParamCaseInsensitive = "case_insensitive"
	ParamCount           = "_count"
	ParamDistinctField   = "distinct_field"
	ParamFieldNames      = "field_names"
	ParamSelect          = "select"
)

var reserved = map[string]bool{
	ParamIndex: true, ParamPageSize: true, ParamPageNumber: true, ParamSort: true,
	ParamCaseInsensitive: true, ParamCount: true, ParamDistinctField: true,
	ParamFieldNames: true, ParamSelect: true,
}

// listParams is everything a list/query request can ask for.
type listParams struct {
	page          Page
	count         bool
	distinctField string
	fieldNames    bool
	filter        map[string]string // raw, uncoerced
}

func parseListParams(req *http.Request) (*listParams, error) {
	q, perr := url.ParseQuery(req.URL.RawQuery)
	if perr != nil {
		return nil, BadRequest("malformed query string: %v", perr)
	}
	lp := &listParams{filter: map[string]string{}}
	var err error
	atoi := func(name string) (int, error) {
		v := q.Get(name)
		if v == "" {
			return 0, nil
		}
		n, e := strconv.Atoi(v)
		if e != nil || n < 0 {
			return 0, BadRequest("invalid %s value: %q", name, v)
		}
		return n, nil
	}
	ab := func(name string) (bool, error) {
		v := q.Get(name)
		if v == "" {
			return false, nil
		}
		b, e := strconv.ParseBool(v)
		if e != nil {
			return false, BadRequest("invalid %s value: %q", name, v)
		}
		return b, nil
	}
	if lp.page.Index, err = atoi(ParamIndex); err != nil {
		return nil, err
	}
	if lp.page.PageSize, err = atoi(ParamPageSize); err != nil {
		return nil, err
	}
	if lp.page.PageNumber, err = atoi(ParamPageNumber); err != nil {
		return nil, err
	}
	if lp.page.CaseInsensitive, err = ab(ParamCaseInsensitive); err != nil {
		return nil, err
	}
	if lp.count, err = ab(ParamCount); err != nil {
		return nil, err
	}
	if lp.fieldNames, err = ab(ParamFieldNames); err != nil {
		return nil, err
	}
	lp.page.Sort = nonEmpty(q[ParamSort])
	lp.page.Select = nonEmpty(q[ParamSelect])
	lp.distinctField = q.Get(ParamDistinctField)
	for k, vs := range q {
		if !reserved[k] && len(vs) > 0 {
			lp.filter[k] = vs[0]
		}
	}
	return lp, nil
}

func nonEmpty(in []string) []string {
	var out []string
	for _, s := range in {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// checkPage verifies that sort and select name real fields.
func checkPage(info *model.Info, p Page) error {
	for _, s := range p.Sort {
		name := strings.TrimPrefix(s, "-")
		if _, ok := info.Resolve(name); !ok {
			return BadRequest("cannot sort by unknown field %q", name)
		}
	}
	for _, s := range p.Select {
		if _, ok := info.Field(s); !ok {
			return BadRequest("cannot select unknown field %q", s)
		}
	}
	return nil
}

// coerceFilter validates a Filter against the record type and converts every
// value to the Go type of the field it targets. It is the single place
// untrusted field names and values are checked, so Stores can rely on them.
func coerceFilter(info *model.Info, in map[string]any) (Filter, error) {
	out := make(Filter, len(in))
	for key, val := range in {
		t, ok := info.Resolve(key)
		if !ok {
			return nil, BadRequest("cannot filter on unknown field %q", key)
		}
		if ops, isOps := IsOperatorMap(val); isOps {
			co := make(map[string]any, len(ops))
			for op, ov := range ops {
				if !Operators[op] {
					return nil, BadRequest("unsupported operator %q on field %q", op, key)
				}
				if op == OpIn || op == OpNin {
					list, ok := ov.([]any)
					if !ok {
						return nil, BadRequest("%s on field %q needs a list", op, key)
					}
					conv := make([]any, len(list))
					for i, e := range list {
						c, err := coerceValue(t, e, key)
						if err != nil {
							return nil, err
						}
						conv[i] = c
					}
					co[op] = conv
					continue
				}
				c, err := coerceValue(t, ov, key)
				if err != nil {
					return nil, err
				}
				co[op] = c
			}
			out[key] = co
			continue
		}
		c, err := coerceValue(t, val, key)
		if err != nil {
			return nil, err
		}
		out[key] = c
	}
	return out, nil
}

// coerceValue converts v (a string from a URL, or a decoded-JSON value) to a
// value of type t. For slice fields the element type is used, so that
// "tags=red" means "tags contains red".
func coerceValue(t reflect.Type, v any, field string) (any, error) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if v == nil {
		return nil, nil
	}
	if t.Kind() == reflect.Slice && t.Elem().Kind() != reflect.Uint8 {
		if list, ok := v.([]any); ok {
			out := make([]any, len(list))
			for i, e := range list {
				c, err := coerceValue(t.Elem(), e, field)
				if err != nil {
					return nil, err
				}
				out[i] = c
			}
			return out, nil
		}
		return coerceValue(t.Elem(), v, field)
	}
	bad := func() (any, error) {
		return nil, BadRequest("value %v for field %q is not a valid %s", v, field, t)
	}
	if reflect.PointerTo(t).Implements(reflect.TypeFor[encoding.TextUnmarshaler]()) {
		s, ok := v.(string)
		if !ok {
			return bad()
		}
		out := reflect.New(t)
		if err := out.Interface().(encoding.TextUnmarshaler).UnmarshalText([]byte(s)); err != nil {
			return bad()
		}
		return out.Elem().Interface(), nil
	}
	out := reflect.New(t).Elem()
	switch t.Kind() {
	case reflect.String:
		s, ok := v.(string)
		if !ok {
			return bad()
		}
		out.SetString(s)
	case reflect.Bool:
		switch x := v.(type) {
		case bool:
			out.SetBool(x)
		case string:
			b, err := strconv.ParseBool(x)
			if err != nil {
				return bad()
			}
			out.SetBool(b)
		default:
			return bad()
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, ok := toInt(v)
		if !ok || out.OverflowInt(n) {
			return bad()
		}
		out.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, ok := toInt(v)
		if !ok || n < 0 || out.OverflowUint(uint64(n)) {
			return bad()
		}
		out.SetUint(uint64(n))
	case reflect.Float32, reflect.Float64:
		f, ok := toFloat(v)
		if !ok {
			return bad()
		}
		out.SetFloat(f)
	case reflect.Interface, reflect.Map, reflect.Struct, reflect.Array:
		if err := checkLiteral(v, field); err != nil {
			return nil, err
		}
		return v, nil
	default:
		return bad()
	}
	return out.Interface(), nil
}

func toInt(v any) (int64, bool) {
	switch x := v.(type) {
	case string:
		n, err := strconv.ParseInt(x, 10, 64)
		return n, err == nil
	case float64:
		n := int64(x)
		return n, float64(n) == x
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	case int:
		return int64(x), true
	case int64:
		return x, true
	}
	return 0, false
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	}
	return 0, false
}

// checkLiteral rejects values that would be read as query operators by a
// store. Operators are only allowed at the top of a field's condition (where
// coerceFilter has already checked them against the allow-list); inside a
// literal value, any "$"-prefixed key is refused, at any depth.
func checkLiteral(v any, field string) error {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if strings.HasPrefix(k, "$") {
				return BadRequest("operator key %q is not allowed inside the value for field %q", k, field)
			}
			if err := checkLiteral(e, field); err != nil {
				return err
			}
		}
	case []any:
		for _, e := range x {
			if err := checkLiteral(e, field); err != nil {
				return err
			}
		}
	}
	return nil
}
