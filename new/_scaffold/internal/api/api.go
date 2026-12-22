/*
Package api describes the app's API routes once, for pkg/routegen to write from them (cmd/routegen): the function
mounting each route's handler (internal/app/registers.go), a Go client of them (internal/codegen/goapiclient), the
scaffoldctl command line program over that client, a command per route (internal/codegen/goapicli, run by
cmd/scaffoldctl), their constants (internal/codegen/routes), and their OpenAPI spec (openapi.json here).

To add a route: put its request and response types in internal/model, write its data function as a Session method in
internal/app, in a shape a pkg/web standard handler takes (internal/handlers), add it to ROUTES, and run `go run
./cmd/routegen` from the module root. This package imports model, never app, so the generator builds even when the
generated registers.go doesn't compile, and rewriting it fixes that.
*/
package api

import (
	"reflect"

	"github.com/factorialhq/factor/routegen"
	"scaffold/internal/model"
)

// The middlewares a Mount names (app.apiRead, app.apiWrite)
const (
	READ  = "READ"
	WRITE = "WRITE"
)

const notes = model.API_PREFIX + "notes"

// ROUTES are the API's routes: notes are listed by a query, read by id, and added, edited and deleted in bulk
var ROUTES = []routegen.Route{
	{
		Path: notes + "/query", Method: routegen.POST, Request: reflect.TypeFor[model.NotesQuery](), NoClient: true,
		Mount: &routegen.Mount{Middleware: READ, Permission: "NotesRead", Handler: "StdApiQuery", DataFunc: "NotesApiQuery"},
		Doc:   &routegen.Doc{Response: reflect.TypeFor[[]model.Note]()},
	},
	{
		Path: notes + "/{id}", Method: routegen.GET, NoClient: true,
		Mount: &routegen.Mount{Middleware: READ, Permission: "NotesRead", Handler: "StdApiGet", DataFunc: "NotesApiGet"},
		Doc:   &routegen.Doc{Response: reflect.TypeFor[model.Note]()},
	},
	{
		Path: notes, Method: routegen.POST, Request: reflect.TypeFor[[]model.NoteCreate](), NoClient: true,
		Mount: &routegen.Mount{Middleware: WRITE, Permission: "NotesWrite", Handler: "StdApiCreate", DataFunc: "NotesApiCreate"},
		Doc:   &routegen.Doc{Response: reflect.TypeFor[model.RowsChanged]()},
	},
	{
		Path: notes, Method: routegen.PATCH, Request: reflect.TypeFor[[]model.NoteUpdate](), NoClient: true,
		Mount: &routegen.Mount{Middleware: WRITE, Permission: "NotesWrite", Handler: "StdApiUnstableUpdate", DataFunc: "NotesApiUpdate"},
		Doc:   &routegen.Doc{Response: reflect.TypeFor[model.RowsChanged]()},
	},
	{
		Path: notes, Method: routegen.DELETE, Request: reflect.TypeFor[[]model.NoteDelete](), NoClient: true,
		Mount: &routegen.Mount{Middleware: WRITE, Permission: "NotesWrite", Handler: "StdApiDelete", DataFunc: "NotesApiDelete"},
		Doc:   &routegen.Doc{Response: reflect.TypeFor[model.RowsChanged]()},
	},
}

const codegen = "scaffold/internal/codegen/"

func errorResponse(description string) map[string]any {
	return routegen.JSONResponse(description, map[string]any{
		"type": "object", "properties": map[string]any{"error": map[string]any{"type": "string"}}, "required": []string{"error"},
	})
}

// CONFIG is how pkg/routegen writes the API. The pages are plain forms, so there are no payload helpers or actions:
// Payloads and Actions are named, as routegen needs them, but not written.
var CONFIG = routegen.Config{
	Routes:   routegen.Package{Path: codegen + "routes"},
	Payloads: routegen.Package{Path: codegen + "payloads"},
	Actions:  routegen.Package{Path: codegen + "actions"},
	Registers: &routegen.Registers{
		Package:    routegen.Package{Path: "scaffold/internal/app"},
		Func:       "registerApi",
		Params:     "r chi.Router, a *App",
		Router:     "r",
		App:        "a",
		Middleware: map[string]string{READ: "apiRead", WRITE: "apiWrite"},
		Handlers:   "handlers",
		// method expressions: the data functions are Session's methods
		Data: "Session",
		Imports: []routegen.Package{
			{Path: "scaffold/internal/handlers"},
			{Path: "github.com/go-chi/chi/v5", Name: "chi"},
		},
	},
	OpenAPI: &routegen.OpenAPI{
		Spec: map[string]any{
			"info":     map[string]any{"title": "Scaffold API", "version": "1.0.0"},
			"security": []any{map[string]any{"bearerAuth": []any{}}},
			"components": map[string]any{"securitySchemes": map[string]any{"bearerAuth": map[string]any{
				"type": "http", "scheme": "bearer", "description": "An API key, which works in the org it was made in.",
			}}},
		},
		Errors: map[string]any{
			"400": errorResponse("BAD REQUEST"),
			"401": errorResponse("UNAUTHORIZED"),
			"403": errorResponse("FORBIDDEN"),
			"404": errorResponse("NOT FOUND"),
			"500": errorResponse("INTERNAL SERVER ERROR"),
		},
	},
	GoAPIClient: &routegen.GoAPIClient{
		Package:    routegen.Package{Path: codegen + "goapiclient"},
		TrimPrefix: model.API_PREFIX,
		Doc: `Package goapiclient is a typed Go client for the app's API: a method per route, taking and returning the app's
own request and response types (internal/model), for Go programs that call it over HTTP, such as scaffoldctl
(goapicli).`,
	},
	GoAPICLI: &routegen.GoAPICLI{
		Package:    routegen.Package{Path: codegen + "goapicli"},
		Program:    "scaffoldctl",
		ConfigFile: ".scaffoldctl",
		KeyVar:     "SCAFFOLDCTL_API_KEY",
		DomainVar:  "SCAFFOLDCTL_DOMAIN",
		Doc: `Package goapicli is the scaffoldctl command line program over goapiclient, run by cmd/scaffoldctl: a command per
API route, named from its method and path (POST /api/v1/notes/query is post-notes-query).

A route's path parameters are its positional arguments, and its request's JSON fields its flags, given before them: a
string or UUID as it is, a number, list or object as JSON. -json gives the whole body instead, or - to read it from
stdin. An array body's flags fill its one element. The answer prints as indented JSON.

It reads its API key and the app's domain from ~/.scaffoldctl, as SCAFFOLDCTL_API_KEY and SCAFFOLDCTL_DOMAIN
KEY=VALUE lines, overridden by environment variables of the same names, or another file with -config. A domain is a
host with an optional port, https unless it's localhost or a loopback address. Make a key on the app's API keys page,
/api-keys.`,
	},
	Regenerate: "go run ./cmd/routegen",
}

// Files are the files routegen writes, by path from the module root
func Files() (map[string][]byte, error) {
	files, err := routegen.Generate(CONFIG, ROUTES)
	if err != nil {
		return nil, err
	}
	return map[string][]byte{
		"internal/codegen/routes/routes.go":           files.Routes,
		"internal/app/registers.go":                   files.Registers,
		"internal/codegen/goapiclient/goapiclient.go": files.GoAPIClient,
		"internal/codegen/goapicli/goapicli.go":       files.GoAPICLI,
		"internal/api/openapi.json":                   append(files.OpenAPI, '\n'),
	}, nil
}
