package routegen

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
)

/*
genPayloads is, for each request type of routes (deduplicated, T and []T apart), an Args struct of ds.Expr fields, a
function building the request from one (or from a slice of them for []T), and the field's JSON keys by Go name. A query
state route gets a request type of its own, its request plus the query.
*/
func genPayloads(cfg Config, routes []Route) []byte {
	types := []reflect.Type{}
	for _, r := range routes {
		if slices.Contains(types, r.Request) {
			continue
		}
		// T and []T, or two types of one name, would both declare TArgs, T() and TF()
		if i := slices.IndexFunc(types, func(t reflect.Type) bool { return elem(t).Name() == elem(r.Request).Name() }); i >= 0 {
			panic(fmt.Sprintf("%s and %s are both requests, and their payload helpers would share a name: give one a type of its own", types[i], r.Request))
		}
		types = append(types, r.Request)
	}
	slices.SortStableFunc(types, byRequest)

	f := newFile()
	var b strings.Builder
	for _, t := range types {
		payloadHelper(f, &b, t)
	}
	seen := map[string]bool{}
	for _, r := range routes {
		if !r.QueryState {
			continue
		}
		if r.Request.Kind() != reflect.Struct {
			panic(fmt.Sprintf("QueryState needs a struct request, not %s, for %s", r.Request, r.Path))
		}
		name := clientName(r) + "Request"
		if seen[name] {
			panic(fmt.Sprintf("two query state routes make the request type %s", name))
		}
		seen[name] = true
		b.WriteString(fstr("\ntype {{name}} struct {\n\t{{input}}\n\tQuery {{query}} `json:\"query\"`\n}\n", map[string]string{
			"name": name, "input": f.typeExpr(r.Request), "query": f.typeExpr(cfg.QueryType),
		}))
	}
	return f.source(cfg, cfg.Payloads, b.String())
}

func payloadHelper(f *file, b *strings.Builder, t reflect.Type) {
	isSlice := t.Kind() == reflect.Slice
	t = elem(t)
	if t.Kind() != reflect.Struct {
		panic(fmt.Sprintf("a request is a struct or a slice of them, not %s", t))
	}
	ds := f.use(Package{Path: dsPath})
	input := "input"
	if isSlice {
		input = "i"
	}
	var fields, obj, keyFields, keys strings.Builder
	for _, field := range exportedFields(t) {
		tag, ok := field.Tag.Lookup("json")
		if !ok {
			panic(fmt.Sprintf("request %s's field %s has no json tag", t, field.Name))
		}
		// the key only, options like omitzero aren't part of it; as encoding/json, "-" isn't sent and "" is the name
		key := strings.Split(tag, ",")[0]
		if key == "-" && tag == "-" {
			continue
		}
		if key == "" {
			key = field.Name
		}
		fmt.Fprintf(&fields, "%s %s.Expr[%s]\n", field.Name, ds, f.typeExpr(field.Type))
		fn := "F"
		if isOmit(field.Type) {
			fn = "OptionalF"
		}
		fmt.Fprintf(&obj, "%s.%s(%q, %s.%s),\n", ds, fn, key, input, field.Name)
		fmt.Fprintf(&keyFields, "%s string\n", field.Name)
		fmt.Fprintf(&keys, "%s: %q,\n", field.Name, key)
	}
	values := map[string]string{
		"name": t.Name(), "type": f.typeExpr(t), "ds": ds, "fields": fields.String(), "obj": obj.String(),
		"keyFields": keyFields.String(), "keys": keys.String(),
	}
	build := fstr("{{ds}}.Obj[{{type}}](\n{{obj}})", values)
	if isSlice {
		values["build"] = fstr("{{ds}}.ArrMap(input, func(i {{name}}Args) {{ds}}.Expr[{{type}}] {\n\treturn ", values) + build + "\n})"
		values["input"] = "[]" + t.Name() + "Args"
		values["result"] = "[]" + values["type"]
	} else {
		values["build"] = build
		values["input"] = t.Name() + "Args"
		values["result"] = values["type"]
	}
	b.WriteString(fstr(`
type {{name}}Args struct {
	{{fields}}
}

func {{name}}(input {{input}}) {{ds}}.Expr[{{result}}] {
	return {{build}}
}

type {{name}}Fields struct {
	{{keyFields}}
}

func {{name}}F() {{name}}Fields {
	return {{name}}Fields{
		{{keys}}
	}
}
`, values))
}

// exportedFields is t's exported fields, an embedded struct's in its place
func exportedFields(t reflect.Type) []reflect.StructField {
	fields := make([]reflect.StructField, 0, t.NumField())
	for i := range t.NumField() {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		if field.Anonymous && field.Type.Kind() == reflect.Struct {
			fields = append(fields, exportedFields(field.Type)...)
			continue
		}
		fields = append(fields, field)
	}
	return fields
}

// isOmit says whether t is an aarondl/opt value that can be left out
func isOmit(t reflect.Type) bool {
	return t.PkgPath() == "github.com/aarondl/opt/omit" || t.PkgPath() == "github.com/aarondl/opt/omitnull"
}
