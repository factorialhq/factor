package routegen

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/invopop/jsonschema"
)

/*
OpenAPI is the OpenAPI 3.1 spec of the routes with a Doc. Request and response bodies are reflected from their Go types
with invopop/jsonschema: a uuid.UUID is a string with the uuid format, a json.RawMessage any value, and aarondl/opt
values the value they hold, null when a pointer or opt value can be (a request's omit values can be left out but refuse
a null). Their definitions go under components/schemas, by type name: one name reflected two different ways fails, so a
type used in a request and a response with different nullability needs a name for each.
*/
type OpenAPI struct {
	// Spec is the spec's top level besides openapi, paths and tags: info, security, components' securitySchemes. The
	// reflected schemas are its components' schemas, replacing any it gives.
	Spec map[string]any
	// Errors are every operation's error responses by status, unless its Doc names its own
	Errors map[string]any
	// TypeSchema, when set, describes a type the reflector would get wrong, such as an int enum written as its name:
	// nil to reflect it
	TypeSchema func(t reflect.Type) *jsonschema.Schema
}

// Doc is a route's OpenAPI operation. Its request body is the route's Request, and its path parameters its path's.
type Doc struct {
	// Tag groups the operation, by default its path's first segment
	Tag string
	// The 200 response: a JSON Response, reflected; or a ResponseSchema; or, for a body that isn't JSON, a binary body
	// of one of RawResponseTypes
	Response         reflect.Type
	ResponseSchema   map[string]any
	RawResponseTypes []string
	// Errors replace OpenAPI.Errors for this operation
	Errors map[string]any
	// Edit makes last changes to the operation, such as a description or examples
	Edit func(operation map[string]any)
}

func (o *OpenAPI) generate(routes []Route) []byte {
	spec := maps.Clone(o.Spec)
	if spec == nil {
		spec = map[string]any{}
	}
	spec["openapi"] = "3.1.0"
	tags := []map[string]string{}
	paths := map[string]map[string]any{}
	for _, r := range routes {
		if r.Doc == nil {
			continue
		}
		if r.Path == "" || r.Method == "" {
			panic(fmt.Sprintf("a documented route needs a path and a method: %q %q", r.Method, r.Path))
		}
		tag := r.Doc.Tag
		if tag == "" {
			tag, _, _ = strings.Cut(strings.TrimPrefix(r.Path, "/"), "/")
		}
		if !slices.ContainsFunc(tags, func(t map[string]string) bool { return t["name"] == tag }) {
			tags = append(tags, map[string]string{"name": tag, "description": ""})
		}
		if paths[r.Path] == nil {
			paths[r.Path] = map[string]any{}
		}
		paths[r.Path][strings.ToLower(string(r.Method))] = o.operation(r, tag)
	}
	spec["tags"] = tags
	spec["paths"] = paths

	// through JSON and back, so every node is a map[string]any or []any for hoistDefs to walk
	encoded, err := json.Marshal(spec)
	if err != nil {
		panic(err)
	}
	var normalized map[string]any
	if err := json.Unmarshal(encoded, &normalized); err != nil {
		panic(err)
	}
	hoistDefs(normalized)
	out, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		panic(err)
	}
	return out
}

func (o *OpenAPI) operation(r Route, tag string) map[string]any {
	var ok map[string]any
	if len(r.Doc.RawResponseTypes) > 0 {
		content := map[string]any{}
		for _, contentType := range r.Doc.RawResponseTypes {
			content[contentType] = map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}
		}
		ok = map[string]any{"description": "OK", "content": content}
	} else if r.Doc.Response != nil {
		ok = JSONResponse("OK", o.Schema(r.Doc.Response, false))
	} else {
		ok = JSONResponse("OK", r.Doc.ResponseSchema)
	}
	responses := map[string]any{"200": ok}
	errors := r.Doc.Errors
	if errors == nil {
		errors = o.Errors
	}
	maps.Copy(responses, errors)

	_, names := PathParams(r.Path)
	params := make([]map[string]any, 0, len(names))
	for _, name := range names {
		params = append(params, map[string]any{"name": name, "in": "path", "required": true, "schema": map[string]any{"type": "string"}})
	}
	operation := map[string]any{"tags": []string{tag}, "summary": "", "responses": responses, "parameters": params}
	if r.Request != nil {
		operation["requestBody"] = map[string]any{
			"required": true,
			"content":  map[string]any{"application/json": map[string]any{"schema": o.Schema(r.Request, true)}},
		}
	}
	if r.Doc.Edit != nil {
		r.Doc.Edit(operation)
	}
	return operation
}

// JSONResponse is a response with a JSON body of schema
func JSONResponse(description string, schema map[string]any) map[string]any {
	return map[string]any{
		"description": description,
		"content":     map[string]any{"application/json": map[string]any{"schema": schema}},
	}
}

// Schema is t's schema with its definitions under $defs, as a request body when request is true, as a response's
// otherwise: they differ in what can be null or left out
func (o *OpenAPI) Schema(t reflect.Type, request bool) map[string]any {
	m := o.reflect(t)
	defs, _ := m["$defs"].(map[string]any)
	if defs == nil {
		defs = map[string]any{}
	}
	delete(m, "$defs")
	fixer := nullFixer{o: o, defs: defs, seen: map[string]bool{}, request: request}
	m = fixer.fix(m, t).(map[string]any)
	defs = reachableDefs(m, defs)
	for name := range defs {
		if strings.HasPrefix(name, "Val[") {
			panic(fmt.Sprintf("api docs: %s reached the schema as an empty object, nullFixer missed an aarondl/opt value", name))
		}
	}
	if len(defs) > 0 {
		m["$defs"] = defs
	}
	return m
}

// reflect is the reflector's schema for t, with its definitions under $defs
func (o *OpenAPI) reflect(t reflect.Type) map[string]any {
	r := &jsonschema.Reflector{
		Mapper: func(t reflect.Type) *jsonschema.Schema {
			switch t {
			case reflect.TypeFor[uuid.UUID]():
				return &jsonschema.Schema{Type: "string", Format: "uuid"}
			case reflect.TypeFor[json.RawMessage]():
				return &jsonschema.Schema{} // any JSON value
			}
			if o.TypeSchema != nil {
				return o.TypeSchema(t)
			}
			return nil // the reflector's own
		},
	}
	encoded, err := json.Marshal(r.ReflectFromType(t))
	if err != nil {
		panic(err)
	}
	var m map[string]any
	if err := json.Unmarshal(encoded, &m); err != nil {
		panic(err)
	}
	// JSON Schema's, which OpenAPI doesn't want in a schema
	delete(m, "$schema")
	delete(m, "$id")
	return m
}

var optPkgPaths = map[string]bool{
	"github.com/aarondl/opt/null":     true,
	"github.com/aarondl/opt/omit":     true,
	"github.com/aarondl/opt/omitnull": true,
}

// optInner is T for aarondl/opt's null.Val[T], omit.Val[T] and omitnull.Val[T]
func optInner(t reflect.Type) (reflect.Type, bool) {
	if t.Kind() != reflect.Struct || !optPkgPaths[t.PkgPath()] {
		return nil, false
	}
	get, ok := t.MethodByName("Get")
	if !ok || get.Type.NumOut() != 2 {
		return nil, false
	}
	return get.Type.Out(0), true
}

/*
nullFixer rewrites what the reflector gets wrong about nulls, walking a schema alongside the Go type it was reflected
from. aarondl/opt values reflect as empty objects (their fields are unexported) instead of the value they hold, and
nothing says a pointer or null value can be null. Definitions reached through $ref are fixed in place, once each.
*/
type nullFixer struct {
	o       *OpenAPI
	defs    map[string]any
	seen    map[string]bool
	request bool
}

func (x nullFixer) fix(node any, t reflect.Type) any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	schema, ok := node.(map[string]any)
	if !ok {
		return node
	}
	if inner, ok := optInner(t); ok {
		sub := x.o.reflect(inner)
		if subDefs, ok := sub["$defs"].(map[string]any); ok {
			for name, def := range subDefs {
				if _, exists := x.defs[name]; !exists {
					x.defs[name] = def
				}
			}
		}
		delete(sub, "$defs")
		return x.fix(sub, inner)
	}
	if ref, ok := schema["$ref"].(string); ok {
		name := strings.TrimPrefix(ref, "#/$defs/")
		if def, ok := x.defs[name]; ok && !x.seen[name] {
			x.seen[name] = true
			x.defs[name] = x.fix(def, t)
		}
		return schema
	}
	switch t.Kind() {
	case reflect.Slice, reflect.Array:
		if items, ok := schema["items"]; ok {
			element := x.fix(items, t.Elem())
			// an array's elements can't be left out; a pointer element encodes nil as null
			if nullable, _ := x.nullability(t.Elem()); nullable {
				element = map[string]any{"oneOf": []any{element, map[string]any{"type": "null"}}}
			}
			schema["items"] = element
		}
	case reflect.Map:
		if values, ok := schema["additionalProperties"].(map[string]any); ok {
			schema["additionalProperties"] = x.fix(values, t.Elem())
		}
	case reflect.Struct:
		if props, ok := schema["properties"].(map[string]any); ok {
			x.fixFields(schema, props, t)
		}
	}
	return schema
}

// fixFields fixes each of a struct's properties, naming fields the way the reflector does
func (x nullFixer) fixFields(schema map[string]any, props map[string]any, t reflect.Type) {
	for i := range t.NumField() {
		f := t.Field(i)
		name := strings.Split(f.Tag.Get("json"), ",")[0]
		if name == "-" {
			continue
		}
		if f.Anonymous && name == "" {
			embedded := f.Type
			if embedded.Kind() == reflect.Pointer {
				embedded = embedded.Elem()
			}
			if embedded.Kind() == reflect.Struct {
				x.fixFields(schema, props, embedded)
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		prop, ok := props[name]
		if !ok {
			continue
		}
		prop = x.fix(prop, f.Type)
		nullable, optional := x.nullability(f.Type)
		if nullable {
			prop = map[string]any{"oneOf": []any{prop, map[string]any{"type": "null"}}}
		}
		props[name] = prop
		if optional {
			if required, ok := schema["required"].([]any); ok {
				schema["required"] = slices.DeleteFunc(required, func(r any) bool { return r == name })
			}
		}
	}
}

/*
nullability says whether a field of type t can be null, and whether it can be left out. Pointers and null values
are always written, as null when they have none. Every opt value is written as null when unset, but a request's omit
values can only be left out: they refuse a null.
*/
func (x nullFixer) nullability(t reflect.Type) (nullable bool, optional bool) {
	if t.Kind() == reflect.Pointer {
		return true, false
	}
	if _, ok := optInner(t); !ok {
		return false, false
	}
	switch t.PkgPath() {
	case "github.com/aarondl/opt/null":
		return true, false
	case "github.com/aarondl/opt/omit":
		return !x.request, x.request
	default: // omitnull
		return true, x.request
	}
}

// reachableDefs is the definitions node refers to, directly or through other definitions
func reachableDefs(node any, defs map[string]any) map[string]any {
	reached := map[string]any{}
	var walk func(node any)
	walk = func(node any) {
		switch v := node.(type) {
		case map[string]any:
			if ref, ok := v["$ref"].(string); ok && strings.HasPrefix(ref, "#/$defs/") {
				name := strings.TrimPrefix(ref, "#/$defs/")
				if def, ok := defs[name]; ok {
					if _, done := reached[name]; !done {
						reached[name] = def
						walk(def)
					}
				}
			}
			for _, child := range v {
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	walk(node)
	return reached
}

/*
EnumerSchema is a string schema listing every value of an int enum made by github.com/dmarkham/enumer (with its IsA<Type>
and String methods), which marshals as its name, so the reflected integer schema would be wrong. nil for anything else.
For OpenAPI.TypeSchema.
*/
func EnumerSchema(t reflect.Type) *jsonschema.Schema {
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
	default:
		return nil
	}
	isValid, ok := t.MethodByName("IsA" + t.Name())
	if !ok || isValid.Type.NumIn() != 1 || isValid.Type.NumOut() != 1 || isValid.Type.Out(0).Kind() != reflect.Bool {
		return nil
	}
	str, ok := t.MethodByName("String")
	if !ok || str.Type.NumIn() != 1 || str.Type.NumOut() != 1 || str.Type.Out(0).Kind() != reflect.String {
		return nil
	}
	values := []any{}
	for i := range 1024 {
		v := reflect.New(t).Elem()
		v.SetInt(int64(i))
		if !isValid.Func.Call([]reflect.Value{v})[0].Bool() {
			continue
		}
		values = append(values, str.Func.Call([]reflect.Value{v})[0].String())
	}
	if len(values) == 0 {
		return nil
	}
	return &jsonschema.Schema{Type: "string", Enum: values}
}

// hoistDefs moves every $defs in spec to components/schemas, pointing their $refs there
func hoistDefs(spec map[string]any) {
	components := map[string]any{}
	var walk func(node any)
	walk = func(node any) {
		switch v := node.(type) {
		case map[string]any:
			if defs, ok := v["$defs"].(map[string]any); ok {
				for name, def := range defs {
					walk(def) // any $defs and $refs inside the definition itself
					component := componentName(name)
					// routes reflect their types separately, so one name can arrive with different schemas (a type used
					// in both a request and a response gets different nullability). Keeping either would depend on map
					// order, and the spec would change between runs.
					if existing, ok := components[component]; ok && !reflect.DeepEqual(existing, def) {
						panic(fmt.Sprintf("api docs: schema %s is reflected two different ways; give one of the types its own name", component))
					}
					components[component] = def
				}
				delete(v, "$defs")
			}
			if ref, ok := v["$ref"].(string); ok && strings.HasPrefix(ref, "#/$defs/") {
				v["$ref"] = "#/components/schemas/" + componentName(strings.TrimPrefix(ref, "#/$defs/"))
			}
			for _, child := range v {
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	walk(spec)

	if len(components) > 0 {
		comp, _ := spec["components"].(map[string]any)
		if comp == nil {
			comp = map[string]any{}
			spec["components"] = comp
		}
		comp["schemas"] = components
	}
}

// componentName is a definition's name with what a component name can't hold as _
func componentName(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.' || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	if b.Len() == 0 {
		return "Schema"
	}
	return b.String()
}
