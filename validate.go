package interlocutor

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/aifimmunology/go-interlocutor/internal/model"
)

// Struct tag validation.
//
//	`validate:"required"`  the field must be non-zero when creating.
//	`validate:"woco"`      write-once-on-create: the field is silently dropped
//	                       from updates, so it can never change after creation.
//	`validate:"-"`         skip this field and anything nested in it.
//
// Tags are honored on nested structs, slices and maps too.

func hasKeyword(tag, kw string) bool {
	for _, k := range strings.Split(tag, ",") {
		if strings.TrimSpace(k) == kw {
			return true
		}
	}
	return false
}

// validateRequired returns a BadRequest for the first required field that is
// zero. v must be addressable or at least a struct/pointer/collection value.
func validateRequired(v reflect.Value, path string) error {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return nil
		}
		return validateRequired(v.Elem(), path)
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			if err := validateRequired(v.Index(i), fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			if err := validateRequired(v.MapIndex(k), fmt.Sprintf("%s.%v", path, k)); err != nil {
				return err
			}
		}
	case reflect.Struct:
		info := model.OfTypeNoID(v.Type())
		for _, f := range info.Fields {
			if f.Validate == "-" {
				continue
			}
			fv := v.FieldByIndex(f.Index)
			name := f.JSON
			if path != "" {
				name = path + "." + f.JSON
			}
			if hasKeyword(f.Validate, "required") && fv.IsZero() {
				return BadRequest("field '%s' is required", name)
			}
			if !fv.IsZero() {
				if err := validateRequired(fv, name); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// stripWoco removes write-once fields from an update body. Updates replace
// fields wholesale, so only top-level fields can be write-once.
func stripWoco(info *model.Info, body map[string]json.RawMessage) {
	for _, f := range info.Fields {
		if hasKeyword(f.Validate, "woco") {
			delete(body, f.JSON)
		}
	}
}
