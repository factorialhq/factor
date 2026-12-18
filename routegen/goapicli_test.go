package routegen

import (
	"reflect"
	"testing"

	"github.com/factorialhq/factor/routegen/internal/fixture/model"
)

func TestGenerateGoAPICLI(t *testing.T) {
	t.Parallel()
	cfg := config()
	cfg.GoAPIClient = &GoAPIClient{Package: Package{Path: fixture + "goapiclient"}, TrimPrefix: "/api/"}
	cfg.GoAPICLI = &GoAPICLI{
		Package: Package{Path: fixture + "goapicli"}, Doc: "Package goapicli calls the API from a shell.",
		Program: "app", ConfigFile: ".app", KeyVar: "APP_KEY", DomainVar: "APP_DOMAIN",
	}
	routes := append(fixtureRoutes(),
		Route{Path: "/api/tasks/{id}", Method: GET, Doc: &Doc{Response: reflect.TypeFor[model.TaskCreate]()}},
		Route{Path: "/api/tasks/{ctx}/raw", Method: GET, Doc: &Doc{RawResponseTypes: []string{"text/markdown"}}},
		Route{Path: "/api/tasks", Method: POST, Request: reflect.TypeFor[model.TaskCreate](), NoClient: true, Doc: &Doc{}},
		Route{Path: "/api/tasks/nulls", Method: PATCH, Request: reflect.TypeFor[[]model.Nulls](), NoClient: true, Doc: &Doc{}},
	)
	files := generate(t, cfg, routes)
	requireContains(t, files.GoAPICLI,
		"// Package goapicli calls the API from a shell.\npackage goapicli",
		`"example.com/app/codegen/goapiclient"`,
		`program = "app"`, `configFile = ".app"`, `keyVar = "APP_KEY"`, `domainVar = "APP_DOMAIN"`,
		"func Main(ctx context.Context, args []string, sys IO) int {",
		"return &goapiclient.Client{BaseURL: baseURL(values[domainVar]), APIKey: values[keyVar]}, domainSource, nil",
		// path parameters are positional arguments, passed to the client's method in order
		"name: \"get-tasks-id\", method: \"GET\", path: \"/api/tasks/{id}\",\n\tparams: []string{\"id\"},",
		"return result(c.GetTasksId(ctx, params[0]))",
		"name: \"get-tasks-ctx-raw\", method: \"GET\", path: \"/api/tasks/{ctx}/raw\",",
		"return result(c.GetTasksCtxRaw(ctx, params[0]))",
		// a request's JSON fields are flags, an embedded struct's among them, decoded as the request's type
		"name: \"post-tasks\", method: \"POST\", path: \"/api/tasks\",\n\thasBody: true,",
		"{\"note\", \"string\", \"`string`\"},\n\t{\"title\", \"string\", \"`string`\"},",
		// a number is JSON
		"{\"status\", \"json\", \"`number`\"},",
		"decode: decodeBody[model.TaskCreate],",
		"return result(c.PostTasks(ctx, request.(model.TaskCreate)))",
		// an array body's flags fill its one element; a field that can be null takes null to clear it, a text one a
		// string otherwise
		"name: \"patch-tasks-nulls\", method: \"PATCH\", path: \"/api/tasks/nulls\",\n\tsliceBody: true,",
		"{\"plain\", \"string\", \"`UUID`\"},",
		"{\"pointer\", \"nullable\", \"`UUID`, null clears it\"},",
		"{\"null\", \"nullable\", \"`UUID`, null clears it\"},",
		"{\"child\", \"json\", \"`JSON`, null clears it\"},",
		"{\"omit\", \"string\", \"`string`, optional\"},",
		"{\"omit_null\", \"json\", \"`number`, null clears it, optional\"},",
		"{\"children\", \"json\", \"`JSON`, optional\"},",
		"decode: decodeBody[[]model.Nulls],",
	)
	// routes without a Doc have no command
	requireMissing(t, files.GoAPICLI, "patch-tasks-id-assign", "\"get-tasks\"")
}
