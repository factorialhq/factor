package routegen

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/factorialhq/factor/routegen/internal/fixture/model"

	"github.com/invopop/jsonschema"
)

func openAPI() *OpenAPI {
	return &OpenAPI{
		Spec:   map[string]any{"info": map[string]any{"title": "Test", "version": "1"}},
		Errors: map[string]any{"500": map[string]any{"description": "FAILED"}},
		TypeSchema: func(t reflect.Type) *jsonschema.Schema {
			if t.PkgPath() == reflect.TypeFor[model.Status]().PkgPath() {
				return EnumerSchema(t)
			}
			return nil
		},
	}
}

func get(t *testing.T, node any, path ...string) any {
	t.Helper()
	for _, key := range path {
		m, ok := node.(map[string]any)
		if !ok {
			t.Fatalf("no %s in %v", strings.Join(path, "."), node)
		}
		node = m[key]
	}
	return node
}

func TestEnumerSchema(t *testing.T) {
	t.Parallel()
	s := EnumerSchema(reflect.TypeFor[model.Status]())
	if s == nil || s.Type != "string" || !slices.Equal(s.Enum, []any{"OPEN", "DONE"}) {
		t.Errorf("got %+v", s)
	}
	for _, typ := range []reflect.Type{reflect.TypeFor[int](), reflect.TypeFor[string]()} {
		if s := EnumerSchema(typ); s != nil {
			t.Errorf("%s: got %+v", typ, s)
		}
	}
}

func nullsDef(t *testing.T, request bool) (def map[string]any, props map[string]any) {
	t.Helper()
	m := openAPI().Schema(reflect.TypeFor[model.Nulls](), request)
	defs, _ := m["$defs"].(map[string]any)
	for name := range defs {
		if strings.HasPrefix(name, "Val[") {
			t.Errorf("opt value left as %s", name)
		}
	}
	def, _ = defs["Nulls"].(map[string]any)
	if def == nil {
		t.Fatalf("no Nulls definition in %v", m)
	}
	props, _ = def["properties"].(map[string]any)
	return def, props
}

// the schema a property allows besides null, nil when it can't be null
func nonNull(prop any) map[string]any {
	oneOf, ok := prop.(map[string]any)["oneOf"].([]any)
	if !ok || len(oneOf) != 2 || oneOf[1].(map[string]any)["type"] != "null" {
		return nil
	}
	return oneOf[0].(map[string]any)
}

func required(def map[string]any, name string) bool {
	r, _ := def["required"].([]any)
	return slices.Contains(r, any(name))
}

// pointers and opt values can be null, and opt values are described by the value they hold
func TestSchemaNullsInResponses(t *testing.T) {
	t.Parallel()
	def, props := nullsDef(t, false)
	if nonNull(props["plain"]) != nil {
		t.Error("plain can be null")
	}
	for name, want := range map[string][2]string{
		"pointer":   {"format", "uuid"},
		"child":     {"$ref", "#/$defs/Child"},
		"null":      {"format", "uuid"},
		"omit":      {"type", "string"}, // a response writes an unset omit value as null
		"omit_null": {"type", "integer"},
		"children":  {"type", "array"},
	} {
		if got := nonNull(props[name]); got == nil || got[want[0]] != want[1] {
			t.Errorf("%s: got %v, want %s %s or null", name, props[name], want[0], want[1])
		}
	}
	for _, name := range []string{"plain", "pointer", "child", "null", "omit", "omit_null", "children"} {
		if !required(def, name) {
			t.Errorf("%s isn't required", name)
		}
	}
}

// a request's omit values can be left out but refuse a null, omitnull ones take either
func TestSchemaNullsInRequests(t *testing.T) {
	t.Parallel()
	def, props := nullsDef(t, true)
	if get(t, props, "omit", "type") != "string" || required(def, "omit") {
		t.Errorf("omit: %v", props["omit"])
	}
	if got := nonNull(props["omit_null"]); got == nil || got["type"] != "integer" || required(def, "omit_null") {
		t.Errorf("omit_null: %v", props["omit_null"])
	}
	if got := nonNull(props["null"]); got == nil || got["format"] != "uuid" || !required(def, "null") {
		t.Errorf("null: %v", props["null"])
	}
}

// one type reflected the same way by several routes shares a component, reflected two ways it fails instead of
// picking one by map order
func TestHoistDefsRejectsConflictingSchemas(t *testing.T) {
	t.Parallel()
	spec := func(firstRequest, secondRequest bool) map[string]any {
		return map[string]any{"paths": map[string]any{
			"/a": openAPI().Schema(reflect.TypeFor[model.Nulls](), firstRequest),
			"/b": openAPI().Schema(reflect.TypeFor[model.Nulls](), secondRequest),
		}}
	}
	same := spec(false, false)
	hoistDefs(same)
	if get(t, same, "components", "schemas", "Nulls") == nil {
		t.Error("Nulls wasn't hoisted")
	}
	panicked := func() (did bool) {
		defer func() { did = recover() != nil }()
		hoistDefs(spec(true, false))
		return false
	}()
	if !panicked {
		t.Error("conflicting schemas were hoisted")
	}
}

func TestGenerateOpenAPI(t *testing.T) {
	t.Parallel()
	cfg := config()
	cfg.OpenAPI = openAPI()
	routes := append(fixtureRoutes(),
		Route{Path: "/api/tasks/{id}", Method: GET, NoClient: true, Doc: &Doc{Response: reflect.TypeFor[model.TaskCreate]()}},
		Route{Path: "/api/tasks/assign", Method: POST, Request: reflect.TypeFor[model.TaskAssignInput](), NoClient: true, Doc: &Doc{
			Tag:            "Writes",
			ResponseSchema: map[string]any{"type": "object"},
			Edit:           func(op map[string]any) { op["description"] = "Assigns" },
		}},
		Route{Path: "/api/export", Method: GET, Doc: &Doc{RawResponseTypes: []string{"text/csv"}, Errors: map[string]any{"404": map[string]any{"description": "NOT FOUND"}}}},
	)
	files := generate(t, cfg, routes)
	var spec map[string]any
	if err := json.Unmarshal(files.OpenAPI, &spec); err != nil {
		t.Fatal(err)
	}
	if spec["openapi"] != "3.1.0" || get(t, spec, "info", "title") != "Test" {
		t.Errorf("top level: %v", spec)
	}
	// tags in the order routes name them, by default the path's first segment
	tags, _ := json.Marshal(spec["tags"])
	if string(tags) != `[{"description":"","name":"api"},{"description":"","name":"Writes"}]` {
		t.Errorf("tags: %s", tags)
	}
	read := get(t, spec, "paths", "/api/tasks/{id}", "get")
	if get(t, read, "responses", "200", "content", "application/json", "schema", "$ref") != "#/components/schemas/TaskCreate" {
		t.Errorf("read response: %v", read)
	}
	if get(t, read, "responses", "500", "description") != "FAILED" || get(t, read, "requestBody") != nil {
		t.Errorf("read: %v", read)
	}
	if params, _ := json.Marshal(get(t, read, "parameters")); string(params) != `[{"in":"path","name":"id","required":true,"schema":{"type":"string"}}]` {
		t.Errorf("parameters: %s", params)
	}
	// enums as their names, components hoisted
	if !slices.Equal(get(t, spec, "components", "schemas", "TaskCreate", "properties", "status", "enum").([]any), []any{"OPEN", "DONE"}) {
		t.Errorf("status: %v", get(t, spec, "components", "schemas", "TaskCreate"))
	}
	write := get(t, spec, "paths", "/api/tasks/assign", "post")
	if get(t, write, "description") != "Assigns" || get(t, write, "requestBody", "content", "application/json", "schema", "$ref") != "#/components/schemas/TaskAssignInput" {
		t.Errorf("write: %v", write)
	}
	raw := get(t, spec, "paths", "/api/export", "get")
	if get(t, raw, "responses", "200", "content", "text/csv", "schema", "format") != "binary" || get(t, raw, "responses", "500") != nil || get(t, raw, "responses", "404") == nil {
		t.Errorf("raw: %v", raw)
	}
	// only routes with a Doc
	if get(t, spec, "paths", "/tasks") != nil {
		t.Error("an undocumented route is in the spec")
	}
}
