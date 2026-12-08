package jsonschema

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
)

func For[T any]() (map[string]any, error) {
	return schema(reflect.TypeFor[T](), map[reflect.Type]bool{})
}
func schema(t reflect.Type, seen map[reflect.Type]bool) (map[string]any, error) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if seen[t] {
		return nil, errors.New("recursive schema: " + t.String())
	}
	seen[t] = true
	defer delete(seen, t)
	s := map[string]any{}
	switch t.Kind() {
	case reflect.Struct:
		p := map[string]any{}
		req := []string{}
		for _, f := range reflect.VisibleFields(t) {
			if !f.IsExported() {
				continue
			}
			if f.Anonymous {
				return nil, errors.New("embedded fields unsupported")
			}
			tag := strings.Split(f.Tag.Get("json"), ",")
			n := tag[0]
			if n == "-" {
				continue
			}
			if n == "" {
				n = f.Name
			}
			v, err := schema(f.Type, seen)
			if err != nil {
				return nil, err
			}
			if d := f.Tag.Get("description"); d != "" {
				v["description"] = d
			}
			if _, exists := p[n]; exists {
				return nil, errors.New("duplicate JSON field " + n)
			}
			p[n] = v
			optional := false
			for _, o := range tag[1:] {
				if o == "string" {
					return nil, errors.New("string-encoded fields unsupported")
				}
				if o == "omitempty" {
					optional = true
				}
			}
			if !optional {
				req = append(req, n)
			}
		}
		s["type"] = "object"
		s["properties"] = p
		s["required"] = req
		s["additionalProperties"] = false
	case reflect.Slice, reflect.Array:
		v, err := schema(t.Elem(), seen)
		if err != nil {
			return nil, err
		}
		s["type"] = "array"
		s["items"] = v
		if t.Kind() == reflect.Array {
			s["minItems"] = t.Len()
			s["maxItems"] = t.Len()
		}
	case reflect.Bool:
		s["type"] = "boolean"
	case reflect.String:
		s["type"] = "string"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		s["type"] = "integer"
	case reflect.Float32, reflect.Float64:
		s["type"] = "number"
	default:
		return nil, errors.New("unsupported schema type: " + t.String())
	}
	return s, nil
}
func Decode(raw []byte, s map[string]any, out any) error {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	if err := checkShape(v, s); err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
func checkShape(v any, s map[string]any) error {
	if v == nil {
		return errors.New("unexpected null")
	}
	switch s["type"] {
	case "object":
		obj, ok := v.(map[string]any)
		if !ok {
			return errors.New("expected object")
		}
		props := s["properties"].(map[string]any)
		for _, k := range s["required"].([]string) {
			if _, ok := obj[k]; !ok {
				return errors.New("missing field " + k)
			}
		}
		for k, val := range obj {
			p, ok := props[k]
			if !ok {
				return errors.New("unknown field " + k)
			}
			if err := checkShape(val, p.(map[string]any)); err != nil {
				return err
			}
		}
	case "array":
		a, ok := v.([]any)
		if !ok {
			return errors.New("expected array")
		}
		if n, ok := s["minItems"].(int); ok && len(a) != n {
			return errors.New("incorrect array length")
		}
		for _, val := range a {
			if err := checkShape(val, s["items"].(map[string]any)); err != nil {
				return err
			}
		}
	}
	return nil
}
