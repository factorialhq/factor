/*
Package routegen generates a server's typed routes from a list of them, for Datastar apps on a chi-style router:

  - route helpers: a constant per path (R_TasksIdAssign = "/tasks/{id}/assign") and a builder filling in its parameters
    (RB_TasksIdAssign(id))
  - payload helpers: for each request type, an Args struct of ds.Expr fields and a function building the request body
    as a typed ds.Expr, so a page can send signals and literals without writing JSON by hand
  - actions: per route with a request, a function returning its Datastar action, e.g.
    @patch('/tasks/abc/assign', {payload: ..., headers: ui.actionHeaders(el, {})})
  - registers, optional: one function mounting each route's handler on the router
  - an OpenAPI 3.1 spec, optional, of the routes that carry a Doc
  - a typed Go client, optional, of the same routes
  - a command line program over that client, optional: a subcommand per route

The caller describes each route once (its path, method, request type, handler expression and docs) and writes the files
Generate returns wherever its packages live:

	files, err := routegen.Generate(routegen.Config{
		Routes:   routegen.Package{Path: "example.com/app/codegen/routes"},
		Payloads: routegen.Package{Path: "example.com/app/codegen/payloads"},
		Actions:  routegen.Package{Path: "example.com/app/codegen/actions"},
	}, routes)

Request types are structs (or slices of them) whose exported fields all have json tags. A field of an
aarondl/opt omit or omitnull type is left out of the body while its expression is empty.
*/
package routegen

import (
	"bytes"
	"cmp"
	"fmt"
	"go/format"
	"reflect"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"unicode"

	"github.com/factorialhq/factor/ds"
	"github.com/factorialhq/factor/ui"
)

// Method is a route's HTTP method, in capitals
type Method string

const (
	GET    Method = "GET"
	POST   Method = "POST"
	PATCH  Method = "PATCH"
	DELETE Method = "DELETE"
)

// Route is one route of the server
type Route struct {
	// Path is a chi pattern, like /tasks/{id}/assign. "" for a payload helper alone, with no action.
	Path   string
	Method Method
	// Request, when set, is the body's type, T or []T: the route gets a payload helper and an action
	Request reflect.Type
	// ClientFunc names its action, and the query state request type (ClientFunc + "Request"). By default it's the
	// request type's name without its Input suffix, or with Ds after it when it has none.
	ClientFunc string
	// NoClient leaves out the payload helper and action, for a route no page calls, such as a public API read
	NoClient bool
	// Options go into the action's request options
	Options RequestOptions
	// QueryState makes the action take a query too, and send it beside the request's fields as "query": for a write
	// whose answer re-renders a list as the page shows it. The request must be a struct, and Config.QueryType set.
	QueryState bool
	// Mount, when set, is the handler Registers mounts for the route, inside its middleware
	Mount *Mount
	// Doc, when set, puts the route in the OpenAPI spec
	Doc *Doc
}

// RequestOptions are a Datastar action's request options
type RequestOptions struct {
	// RequestCancellation is Datastar's requestCancellation, e.g. "disabled" for writes that must not cancel the one
	// before
	RequestCancellation string
	// Headers are sent with the request, beside the ones ui.actionHeaders adds
	Headers map[string]string
	// NoResend: never sent again after a network error. Datastar resends one otherwise, whatever its retry mode, which
	// repeats a write that isn't safe twice (adding rows) when the server got it but the answer was lost.
	NoResend bool
}

// Package is a Go package: its import path, and its name when that isn't the path's last element
type Package struct {
	Path string
	Name string
}

func (p Package) name() string {
	if p.Name != "" {
		return p.Name
	}
	return pathName(p.Path)
}

// pathName is the name a package at path goes by unless it says otherwise: its last element, or the one before a
// major version (github.com/go-chi/chi/v5 is chi)
func pathName(path string) string {
	elems := strings.Split(path, "/")
	if last := elems[len(elems)-1]; len(elems) == 1 || !majorVersion.MatchString(last) {
		return last
	}
	return elems[len(elems)-2]
}

type Config struct {
	// Routes, Payloads and Actions are the generated packages
	Routes, Payloads, Actions Package
	// Registers, when set, generates the function mounting the routes' handlers
	Registers *Registers
	// OpenAPI, when set, generates the spec of the routes with a Doc
	OpenAPI *OpenAPI
	// GoAPIClient, when set, generates a Go client of the routes with a Doc
	GoAPIClient *GoAPIClient
	// GoAPICLI, when set, generates a command line program over the GoAPIClient, which it needs
	GoAPICLI *GoAPICLI
	// QueryType is what a QueryState route sends as its query
	QueryType reflect.Type
	// Regenerate is the command the generated files' header tells a reader to run instead of editing, e.g. "go
	// generate". Optional
	Regenerate string
}

/*
Registers is the function mounting the routes' handlers. Each route with a Mount becomes
Router.Method(path, handler), with the method title-cased (r.Get, r.Post...), as chi's router takes them, and the
handler written from the Mount with the names below.
*/
type Registers struct {
	Package Package
	// Func is the function's name, Params its parameters, e.g. "r *chi.Mux, app handlers.App"
	Func, Params string
	// Router is the parameter routes are mounted on, e.g. "r"
	Router string
	// App is the parameter whose methods are the middlewares, e.g. "app"
	App string
	// Middleware is the method of App wrapping each kind of route, by the kind a Mount names, e.g. "READ":
	// "ReadMiddleware"
	Middleware map[string]string
	// Handlers and Data are the names of the packages a Mount's handler and data function are in, e.g. "handlers"
	// and "data"
	Handlers, Data string
	// Permission goes before a Mount's permission, e.g. "enums.P_" makes WRITE enums.P_WRITE
	Permission string
	// Imports are the packages Params, the handlers, data functions and permissions name, all imported: list only
	// those they use
	Imports []Package
}

/*
Mount is a route's handler inside its middleware: App.Middleware(Permission, Handlers.Handler(Data.DataFunc)) with
Registers' names, leaving out the permission and data function when unset. E.g. app.WriteMiddleware(enums.P_WRITE,
handlers.StdCreate(data.TasksCreate)).
*/
type Mount struct {
	// Middleware is the route's kind, a key of Registers.Middleware
	Middleware string
	// Permission, when set, is the middleware's first argument, after Registers.Permission
	Permission string
	// Handler is the handler's name in Registers.Handlers: a handler, or with DataFunc a function making one
	Handler string
	// DataFunc, when set, is the function in Registers.Data that Handler wraps
	DataFunc string
}

// Files are the generated sources, and the OpenAPI spec as JSON. Registers, OpenAPI, GoAPIClient and GoAPICLI are nil
// when not configured.
type Files struct {
	Routes, Payloads, Actions, Registers, GoAPIClient, GoAPICLI []byte
	OpenAPI                                                     []byte
}

// Generate returns the generated files for routes
func Generate(cfg Config, routes []Route) (files Files, err error) {
	defer func() {
		if r := recover(); r != nil {
			files, err = Files{}, fmt.Errorf("routegen: %v\n%s", r, debug.Stack())
		}
	}()
	for _, p := range []Package{cfg.Routes, cfg.Payloads, cfg.Actions} {
		if p.Path == "" {
			return Files{}, fmt.Errorf("routegen: Config.Routes, Payloads and Actions all need a Path")
		}
	}
	mounted := map[string]bool{}
	for _, r := range routes {
		if r.Mount == nil && r.Doc == nil {
			continue
		}
		// the router and the spec would keep only one of them; chi matches a param whatever its name
		key := strings.ToUpper(string(r.Method)) + " " + pathParam.ReplaceAllString(r.Path, "{}")
		if mounted[key] {
			return Files{}, fmt.Errorf("routegen: two routes are %s", key)
		}
		mounted[key] = true
	}
	clients := slices.DeleteFunc(slices.Clone(routes), func(r Route) bool { return r.Request == nil || r.NoClient })
	for _, r := range clients {
		if r.QueryState && cfg.QueryType == nil {
			return Files{}, fmt.Errorf("routegen: %s %s has QueryState but Config.QueryType is nil", r.Method, r.Path)
		}
	}
	files.Routes = genRoutes(cfg, routes)
	files.Payloads = genPayloads(cfg, clients)
	files.Actions = genActions(cfg, clients)
	if cfg.Registers != nil {
		files.Registers = genRegisters(cfg, *cfg.Registers, routes)
	}
	if cfg.OpenAPI != nil || cfg.GoAPIClient != nil {
		var documented []reflect.Type
		for _, r := range routes {
			if r.Doc != nil {
				documented = append(documented, r.Request, r.Doc.Response)
			}
		}
		requireOmitzero(documented...)
	}
	if cfg.OpenAPI != nil {
		files.OpenAPI = cfg.OpenAPI.generate(routes)
	}
	if cfg.GoAPIClient != nil {
		files.GoAPIClient = genGoAPIClient(cfg, *cfg.GoAPIClient, routes)
	}
	if cfg.GoAPICLI != nil {
		files.GoAPICLI = genGoAPICLI(cfg, *cfg.GoAPICLI, routes)
	}
	return files, nil
}

// PathToVar is a path's name in the generated route helpers: /tasks/{id}/assign-to is TasksIdAssignTo
func PathToVar(path string) string {
	var b strings.Builder
	upper := true
	for _, r := range path {
		switch r {
		case '/', '-', ' ':
			upper = true
		case '{', '}':
		default:
			// a word's first letter is a capital, even after digits: model-3d is Model3D
			if !unicode.IsLetter(r) {
				b.WriteRune(r)
			} else if upper {
				b.WriteRune(unicode.ToUpper(r))
				upper = false
			} else {
				b.WriteRune(unicode.ToLower(r))
			}
		}
	}
	return b.String()
}

// PathParams is path as a format string, each {param} a %s, and its params' names in order
func PathParams(path string) (string, []string) {
	params := []string{}
	format := pathParam.ReplaceAllStringFunc(path, func(m string) string {
		params = append(params, m[1:len(m)-1])
		return "%s"
	})
	return format, params
}

var pathParam = regexp.MustCompile(`\{[^{}]*\}`)

// clientName is r's action name
func clientName(r Route) string {
	if r.ClientFunc != "" {
		return r.ClientFunc
	}
	name := elem(r.Request).Name()
	if trimmed, ok := strings.CutSuffix(name, "Input"); ok {
		return trimmed
	}
	return name + "Ds"
}

// elem is a request's struct, T for []T
func elem(t reflect.Type) reflect.Type {
	if t.Kind() == reflect.Slice {
		return t.Elem()
	}
	return t
}

// byRequest orders by the request struct's package and name
func byRequest(a, b reflect.Type) int {
	a, b = elem(a), elem(b)
	return cmp.Or(cmp.Compare(a.PkgPath(), b.PkgPath()), cmp.Compare(a.Name(), b.Name()))
}

var (
	dsPath = reflect.TypeFor[ds.Field]().PkgPath()
	uiPath = reflect.TypeFor[ui.Shortcut]().PkgPath()
)

// file writes Go source files, importing the packages they name
type file struct {
	imports map[string]string // import path → name
	names   map[string]string // name → import path
	doc     string            // the package's doc comment, without its slashes
}

func newFile() *file {
	return &file{imports: map[string]string{}, names: map[string]string{}}
}

// use imports p, and is the name to qualify its identifiers with
func (f *file) use(p Package) string {
	name := p.name()
	if n, ok := f.imports[p.Path]; ok {
		return n
	}
	if other, ok := f.names[name]; ok {
		panic(fmt.Sprintf("packages %s and %s are both named %s", other, p.Path, name))
	}
	f.imports[p.Path] = name
	f.names[name] = p.Path
	return name
}

func (f *file) importBlock() string {
	if len(f.imports) == 0 {
		return ""
	}
	var std, other []string
	for path, name := range f.imports {
		line := fmt.Sprintf("%q", path)
		if name != pathName(path) {
			line = name + " " + line
		}
		if strings.Contains(strings.Split(path, "/")[0], ".") {
			other = append(other, line)
		} else {
			std = append(std, line)
		}
	}
	slices.Sort(std)
	slices.Sort(other)
	lines := std
	if len(other) > 0 && len(std) > 0 {
		lines = append(lines, "")
	}
	lines = append(lines, other...)
	return "import (\n" + strings.Join(lines, "\n") + "\n)\n"
}

// source is the formatted file of package pkg with body
func (f *file) source(cfg Config, pkg Package, body string) []byte {
	var b bytes.Buffer
	b.WriteString("// Code generated by routegen. DO NOT EDIT.\n")
	if cfg.Regenerate != "" {
		fmt.Fprintf(&b, "// Regenerate with %s.\n", cfg.Regenerate)
	}
	b.WriteString("\n")
	for line := range strings.Lines(f.doc) {
		b.WriteString(strings.TrimRight("// "+line, " \n") + "\n")
	}
	fmt.Fprintf(&b, "package %s\n\n", pkg.name())
	b.WriteString(f.importBlock())
	b.WriteString(body)
	out, err := format.Source(b.Bytes())
	if err != nil {
		panic(fmt.Sprintf("formatting %s: %v\n%s", pkg.Path, err, b.String()))
	}
	return out
}

// qualified matches a package-qualified name inside a generic type's arguments, e.g.
// github.com/aarondl/opt/omit.Val or example.com/app/enums.Status
var qualified = regexp.MustCompile(`([A-Za-z0-9_.\-/]+)\.([A-Za-z_][A-Za-z0-9_]*)`)

// majorVersion matches a module's major version suffix, which isn't its package's name
var majorVersion = regexp.MustCompile(`^v[0-9]+$`)

// typeExpr writes t as Go source, importing the packages it names
func (f *file) typeExpr(t reflect.Type) string {
	if t.Name() != "" {
		if t.PkgPath() == "" {
			return t.Name() // predeclared
		}
		name := t.Name()
		pkgName := strings.TrimSuffix(t.String(), "."+name)
		alias := f.use(Package{Path: t.PkgPath(), Name: pkgName})
		if open := strings.Index(name, "["); open >= 0 {
			name = name[:open] + qualified.ReplaceAllStringFunc(name[open:], func(m string) string {
				sub := qualified.FindStringSubmatch(m)
				path := sub[1]
				pkgName := path[strings.LastIndex(path, "/")+1:]
				if !isIdent(pkgName) || majorVersion.MatchString(pkgName) {
					panic(fmt.Sprintf("can't tell the name of package %s, in the type %s: name the type outside a type argument", path, t))
				}
				return f.use(Package{Path: path, Name: pkgName}) + "." + sub[2]
			})
		}
		return alias + "." + name
	}
	switch t.Kind() {
	case reflect.Slice:
		return "[]" + f.typeExpr(t.Elem())
	case reflect.Array:
		return fmt.Sprintf("[%d]%s", t.Len(), f.typeExpr(t.Elem()))
	case reflect.Pointer:
		return "*" + f.typeExpr(t.Elem())
	case reflect.Map:
		return "map[" + f.typeExpr(t.Key()) + "]" + f.typeExpr(t.Elem())
	}
	if strings.ContainsAny(t.String(), "./") {
		panic(fmt.Sprintf("can't write the type %s", t))
	}
	return t.String() // e.g. interface {}
}

var ident = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func isIdent(s string) bool {
	return ident.MatchString(s)
}

var placeholder = regexp.MustCompile(`\{\{[a-zA-Z0-9_]+\}\}`)

// fstr fills each {{key}} in tmpl from values
func fstr(tmpl string, values map[string]string) string {
	return placeholder.ReplaceAllStringFunc(tmpl, func(match string) string {
		key := strings.TrimSuffix(strings.TrimPrefix(match, "{{"), "}}")
		value, ok := values[key]
		if !ok {
			panic(fmt.Sprintf("missing template value %q", key))
		}
		return value
	})
}
