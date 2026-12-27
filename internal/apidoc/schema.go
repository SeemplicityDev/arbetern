package apidoc

import (
	"encoding"
	"encoding/json"
	"path"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Schema is a JSON Schema written out by hand, for an answer that has no Go type of its own.
type Schema map[string]any

// Fields is the schema of a flat object, given each property's JSON type.
func Fields(types map[string]string) Schema {
	props := map[string]any{}
	for name, typ := range types {
		props[name] = map[string]any{"type": typ}
	}
	return Schema{"type": "object", "properties": props}
}

// ownPackage is the package whose types need no prefix to be told apart: most of what the API answers with is declared in it.
const ownPackage = "api"

type schemaSet struct {
	defs   map[string]any
	names  map[reflect.Type]string
	owners map[string]reflect.Type
}

func newSchemaSet() *schemaSet {
	return &schemaSet{defs: map[string]any{}, names: map[reflect.Type]string{}, owners: map[string]reflect.Type{}}
}

var (
	timeType      = reflect.TypeOf(time.Time{})
	rawType       = reflect.TypeOf(json.RawMessage(nil))
	jsonMarshaler = reflect.TypeOf((*json.Marshaler)(nil)).Elem()
	textMarshaler = reflect.TypeOf((*encoding.TextMarshaler)(nil)).Elem()
	unsafeName    = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

func (s *schemaSet) of(v any) map[string]any {
	if hand, ok := v.(Schema); ok {
		return hand
	}
	return s.typeOf(reflect.TypeOf(v))
}

func (s *schemaSet) typeOf(t reflect.Type) map[string]any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	implements := func(i reflect.Type) bool { return t.Implements(i) || reflect.PointerTo(t).Implements(i) }
	switch {
	case t == timeType:
		return map[string]any{"type": "string", "format": "date-time"}
	case t == rawType || implements(jsonMarshaler):
		return map[string]any{}
	case implements(textMarshaler):
		return map[string]any{"type": "string"}
	}
	switch t.Kind() {
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return map[string]any{"type": "string", "contentEncoding": "base64"}
		}
		return map[string]any{"type": "array", "items": s.typeOf(t.Elem())}
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": s.typeOf(t.Elem())}
	case reflect.Struct:
		if t.Name() == "" {
			return s.object(t)
		}
		name := s.nameOf(t)
		if _, done := s.defs[name]; !done {
			s.defs[name] = map[string]any{}
			s.defs[name] = s.object(t)
		}
		return map[string]any{"$ref": "#/components/schemas/" + name}
	}
	return map[string]any{}
}

func (s *schemaSet) nameOf(t reflect.Type) string {
	if n, ok := s.names[t]; ok {
		return n
	}
	pkg := path.Base(t.PkgPath())
	name := t.Name()
	if pkg != ownPackage && pkg != "." {
		name = pkg + "." + name
	}
	base := unsafeName.ReplaceAllString(name, "_")
	name = base
	for i := 2; s.owners[name] != nil; i++ {
		name = base + strconv.Itoa(i)
	}
	s.owners[name] = t
	s.names[t] = name
	return name
}

func (s *schemaSet) object(t reflect.Type) map[string]any {
	props := map[string]any{}
	s.fields(t, props)
	return map[string]any{"type": "object", "properties": props}
}

func (s *schemaSet) fields(t reflect.Type, props map[string]any) {
	var embedded []reflect.Type
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if f.Anonymous && name == "" {
			ft := f.Type
			for ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct {
				embedded = append(embedded, ft)
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		props[name] = s.typeOf(f.Type)
	}
	// encoding/json lets a field of the outer struct shadow a promoted one of the same name.
	for _, et := range embedded {
		promoted := map[string]any{}
		s.fields(et, promoted)
		for name, schema := range promoted {
			if _, shadowed := props[name]; !shadowed {
				props[name] = schema
			}
		}
	}
}
