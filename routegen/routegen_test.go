package routegen

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/factorialhq/factor/routegen/internal/fixture/model"
)

const fixture = "example.com/app/codegen/"

func config() Config {
	return Config{
		Routes:   Package{Path: fixture + "routes"},
		Payloads: Package{Path: fixture + "payloads"},
		Actions:  Package{Path: fixture + "actions"},
		Registers: &Registers{
			Package: Package{Path: fixture + "registers"},
			Func:    "Register", Params: "r *chi.Mux, app handlers.App", Router: "r",
			App: "app", Middleware: map[string]string{"read": "Read", "write": "Write"},
			Handlers: "handlers", Data: "data", Permission: "perms.P_",
			Imports: []Package{
				{Path: "github.com/go-chi/chi/v5"},
				{Path: "example.com/app/handlers"},
				{Path: "example.com/app/data"},
				{Path: "example.com/app/perms"},
			},
		},
		QueryType:  reflect.TypeFor[model.Query](),
		Regenerate: "go generate",
	}
}

func fixtureRoutes() []Route {
	return []Route{
		{Path: "/tasks", Method: GET, Mount: &Mount{Middleware: "read", Handler: "Tasks"}},
		{Path: "/tasks/{id}/assign", Method: PATCH, Request: reflect.TypeFor[model.TaskAssignInput](), Mount: &Mount{Middleware: "write", Handler: "Assign"}},
		{
			Path: "/tasks/move", Method: PATCH, Request: reflect.TypeFor[[]model.TaskMoveInput](),
			Mount: &Mount{Middleware: "write", Permission: "TASKS", Handler: "StdUpdate", DataFunc: "TasksMove"},
		},
		// a payload helper alone
		{Request: reflect.TypeFor[model.Query]()},
		{
			Path: "/tasks/{id}/picker/{lineId}/select", Method: POST, Request: reflect.TypeFor[model.TaskCreate](),
			ClientFunc: "PickerSelect", QueryState: true,
			Options: RequestOptions{RequestCancellation: "disabled", NoResend: true, Headers: map[string]string{"x-skip-refresh": "true"}},
		},
		{Path: "/api/tasks", Method: POST, Request: reflect.TypeFor[model.Query](), NoClient: true},
	}
}

func generate(t *testing.T, cfg Config, routes []Route) Files {
	t.Helper()
	files, err := Generate(cfg, routes)
	if err != nil {
		t.Fatal(err)
	}
	for name, src := range map[string][]byte{"routes": files.Routes, "payloads": files.Payloads, "actions": files.Actions, "registers": files.Registers, "goapiclient": files.GoAPIClient, "goapicli": files.GoAPICLI} {
		if src == nil {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), name+".go", src, parser.AllErrors)
		if err != nil {
			t.Fatalf("generated %s doesn't parse: %v\n%s", name, err, src)
		}
		// parsing doesn't catch a name declared twice
		declared := map[string]bool{}
		for _, decl := range parsed.Decls {
			for _, n := range declNames(decl) {
				if declared[n] {
					t.Fatalf("generated %s declares %s twice\n%s", name, n, src)
				}
				declared[n] = true
			}
		}
	}
	return files
}

// declNames is the top-level names decl declares
func declNames(decl ast.Decl) []string {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		if d.Recv != nil { // a method, named on its type
			return []string{types.ExprString(d.Recv.List[0].Type) + "." + d.Name.Name}
		}
		return []string{d.Name.Name}
	case *ast.GenDecl:
		var names []string
		for _, spec := range d.Specs {
			switch s := spec.(type) {
			case *ast.TypeSpec:
				names = append(names, s.Name.Name)
			case *ast.ValueSpec:
				for _, n := range s.Names {
					names = append(names, n.Name)
				}
			}
		}
		return names
	}
	return nil
}

var spaces = regexp.MustCompile(`[ \t]+`)

// requireContains checks src has each of wants, ignoring gofmt's alignment
func requireContains(t *testing.T, src []byte, wants ...string) {
	t.Helper()
	squeezed := spaces.ReplaceAllString(string(src), " ")
	for _, want := range wants {
		if !strings.Contains(squeezed, spaces.ReplaceAllString(want, " ")) {
			t.Errorf("generated code is missing %q\n%s", want, src)
		}
	}
}

func requireMissing(t *testing.T, src []byte, unwanted ...string) {
	t.Helper()
	for _, u := range unwanted {
		if strings.Contains(string(src), u) {
			t.Errorf("generated code has %q\n%s", u, src)
		}
	}
}

func TestPathToVar(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]string{
		"/procedures":                       "Procedures",
		"/hello/{id}":                       "HelloId",
		"/tasks/{id}/requirements/{lineId}": "TasksIdRequirementsLineid",
		"/api/v1/model-3d/attach":           "ApiV1Model3DAttach",
		"/data-tables/rows_add":             "DataTablesRows_add",
	} {
		if got := PathToVar(path); got != want {
			t.Errorf("PathToVar(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestPathParams(t *testing.T) {
	t.Parallel()
	format, params := PathParams("/hello/{id}/{step_id}/goodbye")
	if format != "/hello/%s/%s/goodbye" || strings.Join(params, ",") != "id,step_id" {
		t.Errorf("got %q %v", format, params)
	}
	if _, params := PathParams("/hello"); len(params) != 0 {
		t.Errorf("got %v", params)
	}
}

func TestGenerateRoutes(t *testing.T) {
	t.Parallel()
	files := generate(t, config(), fixtureRoutes())
	requireContains(t, files.Routes,
		"// Code generated by routegen. DO NOT EDIT.\n// Regenerate with go generate.\n\npackage routes",
		`const R_Tasks = "/tasks"`,
		"func RB_Tasks() string {\n\treturn \"/tasks\"\n}",
		`const R_TasksIdPickerLineidSelect = "/tasks/{id}/picker/{lineId}/select"`,
		"func RB_TasksIdPickerLineidSelect(id, lineId string) string {\n\treturn fmt.Sprintf(\"/tasks/%s/picker/%s/select\", id, lineId)\n}",
		// a NoClient route still gets its path
		`const R_ApiTasks = "/api/tasks"`,
	)
}

func TestGeneratePayloads(t *testing.T) {
	t.Parallel()
	files := generate(t, config(), fixtureRoutes())
	requireContains(t, files.Payloads,
		`"github.com/factorialhq/factor/ds"`,
		`"github.com/factorialhq/factor/routegen/internal/fixture/model"`,
		`"github.com/aarondl/opt/omit"`,
		`"github.com/google/uuid"`,
		"type TaskAssignInputArgs struct {\n\tId ds.Expr[uuid.UUID]\n\tAssignee ds.Expr[omit.Val[string]]\n}",
		"func TaskAssignInput(input TaskAssignInputArgs) ds.Expr[model.TaskAssignInput] {",
		`ds.F("id", input.Id),`,
		// an omit value is left out while empty, and the key leaves its options behind
		`ds.OptionalF("assignee", input.Assignee),`,
		// a slice request builds each of its items
		"func TaskMoveInput(input []TaskMoveInputArgs) ds.Expr[[]model.TaskMoveInput] {\n\treturn ds.ArrMap(input, func(i TaskMoveInputArgs) ds.Expr[model.TaskMoveInput] {",
		// as encoding/json: a tag without a key is keyed by the field's name, and "-" isn't sent
		`ds.F("Position", i.Position),`,
		// a payload helper alone
		"func Query(input QueryArgs) ds.Expr[model.Query] {",
		"func TaskAssignInputF() TaskAssignInputFields {\n\treturn TaskAssignInputFields{\n\t\tId: \"id\",\n\t\tAssignee: \"assignee\",",
		// an embedded struct's fields join the request's
		"type TaskCreateArgs struct {\n\tNote ds.Expr[string]\n\tTitle ds.Expr[string]\n\tStatus ds.Expr[model.Status]\n}",
		"func TaskCreate(input TaskCreateArgs) ds.Expr[model.TaskCreate] {\n\treturn ds.Obj[model.TaskCreate](\n\t\tds.F(\"note\", input.Note),",
		// a query state route's request
		"type PickerSelectRequest struct {\n\tmodel.TaskCreate\n\tQuery model.Query `json:\"query\"`\n}",
	)
	requireMissing(t, files.Payloads, "Cache")
}

func TestGenerateActions(t *testing.T) {
	t.Parallel()
	files := generate(t, config(), fixtureRoutes())
	requireContains(t, files.Actions,
		`"example.com/app/codegen/payloads"`,
		`"example.com/app/codegen/routes"`,
		`"github.com/factorialhq/factor/ui"`,
		// named from the request type, without its Input suffix
		"func TaskAssign(id string, args payloads.TaskAssignInputArgs) string {\n\treturn ui.Fstr(\"@patch('{{route}}', {payload: {{payload}}, headers: ui.actionHeaders(el, {})})\", map[string]string{\n\t\t\"route\": routes.RB_TasksIdAssign(id),\n\t\t\"payload\": payloads.TaskAssignInput(args).JS(),",
		"func TaskMove(args []payloads.TaskMoveInputArgs) string {",
		"func PickerSelect(id, lineId string, args payloads.TaskCreateArgs, query ds.Expr[model.Query]) string {\n\tpayload := ds.ExtendObj[payloads.PickerSelectRequest](\n\t\tpayloads.TaskCreate(args),\n\t\tds.F(\"query\", query),\n\t)",
		`"@post('{{route}}', {payload: {{payload}}, requestCancellation: \"disabled\", retryMaxCount: 0, headers: ui.actionHeaders(el, {\"x-skip-refresh\":\"true\"})})"`,
		`"payload": payload.JS(),`,
	)
	// a NoClient route, and a payload helper alone, have no action
	requireMissing(t, files.Actions, "func Query")
}

func TestGenerateRegisters(t *testing.T) {
	t.Parallel()
	files := generate(t, config(), fixtureRoutes())
	requireContains(t, files.Registers,
		"package registers",
		`"example.com/app/handlers"`,
		`"github.com/go-chi/chi/v5"`,
		"func Register(r *chi.Mux, app handlers.App) {\n\tr.Get(\"/tasks\", app.Read(handlers.Tasks))\n\tr.Patch(\"/tasks/{id}/assign\", app.Write(handlers.Assign))\n\tr.Patch(\"/tasks/move\", app.Write(perms.P_TASKS, handlers.StdUpdate(data.TasksMove)))\n}",
	)
	requireMissing(t, files.Registers, "chi \"")

	cfg := config()
	cfg.Registers = nil
	if files := generate(t, cfg, fixtureRoutes()); files.Registers != nil || files.OpenAPI != nil || files.GoAPIClient != nil {
		t.Error("registers, OpenAPI or client made without their config")
	}
}

func TestGenerateRefuses(t *testing.T) {
	t.Parallel()
	noQuery := config()
	noQuery.QueryType = nil
	for name, c := range map[string]struct {
		cfg    Config
		routes []Route
		want   string
	}{
		"no packages": {Config{}, nil, "need a Path"},
		"two actions one name": {config(), []Route{
			{Path: "/a", Method: POST, Request: reflect.TypeFor[model.TaskAssignInput]()},
			{Path: "/b", Method: POST, Request: reflect.TypeFor[model.TaskCreate](), ClientFunc: "TaskAssign"},
		}, "two routes make the action TaskAssign"},
		"query state without a query type": {noQuery, []Route{
			{Path: "/a", Method: POST, Request: reflect.TypeFor[model.TaskCreate](), QueryState: true},
		}, "Config.QueryType is nil"},
		"query state on a slice": {config(), []Route{
			{Path: "/a", Method: POST, Request: reflect.TypeFor[[]model.TaskCreate](), QueryState: true},
		}, "QueryState needs a struct request"},
		"a field without a json tag": {config(), []Route{
			{Path: "/a", Method: POST, Request: reflect.TypeFor[model.NoTag]()},
		}, "has no json tag"},
		"one route twice": {config(), []Route{
			{Path: "/a/{id}", Method: POST, Mount: &Mount{Middleware: "write", Handler: "A"}},
			{Path: "/a/{x}", Method: POST, Mount: &Mount{Middleware: "write", Handler: "B"}},
		}, "two routes are POST /a/{}"},
		"a mount of an unknown kind": {config(), []Route{
			{Path: "/a", Method: POST, Mount: &Mount{Middleware: "delete", Handler: "A"}},
		}, `no middleware for the kind "delete"`},
		"two paths one name": {config(), []Route{{Path: "/a-b"}, {Path: "/a/b"}}, "both named AB"},
		"T and []T": {config(), []Route{
			{Path: "/a", Method: POST, Request: reflect.TypeFor[model.TaskCreate]()},
			{Path: "/b", Method: POST, Request: reflect.TypeFor[[]model.TaskCreate](), ClientFunc: "TaskCreateMany"},
		}, "share a name"},
		"a request without a method": {config(), []Route{
			{Path: "/a", Request: reflect.TypeFor[model.TaskCreate]()},
		}, "no method"},
	} {
		_, err := Generate(c.cfg, c.routes)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want an error with %q", name, err, c.want)
		}
	}
}
