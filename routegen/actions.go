package routegen

import (
	"cmp"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/factorialhq/factor/ui"
)

/*
genActions is a function per action name, taking the route's path parameters, its request's Args (and a query, for a
query state route), and returning the route's Datastar action: its method, the URL, the payload and the request options,
with ui.actionHeaders adding the headers dialogs and forms send.
*/
func genActions(cfg Config, routes []Route) []byte {
	seen := map[string]bool{}
	actions := []Route{}
	for _, r := range routes {
		if r.Path == "" {
			continue // a payload helper alone
		}
		name := clientName(r)
		if seen[name] {
			panic(fmt.Sprintf("two routes make the action %s: give one a ClientFunc, or NoClient", name))
		}
		seen[name] = true
		actions = append(actions, r)
	}
	slices.SortFunc(actions, func(a, b Route) int {
		return cmp.Or(byRequest(a.Request, b.Request), cmp.Compare(a.Path, b.Path), cmp.Compare(clientName(a), clientName(b)))
	})

	f := newFile()
	values := map[string]string{
		"ds":       f.use(Package{Path: dsPath}),
		"ui":       f.use(Package{Path: uiPath}),
		"payloads": f.use(cfg.Payloads),
		"routes":   f.use(cfg.Routes),
	}
	var b strings.Builder
	for _, r := range actions {
		if r.Method == "" {
			panic(fmt.Sprintf("the route %s has a request but no method", r.Path))
		}
		_, params := PathParams(r.Path)
		values["name"] = clientName(r)
		values["input"] = elem(r.Request).Name()
		values["params"] = ""
		if len(params) > 0 {
			values["params"] = strings.Join(params, ", ") + " string, "
		}
		values["args"] = values["payloads"] + "." + values["input"] + "Args"
		if r.Request.Kind() == reflect.Slice {
			values["args"] = "[]" + values["args"]
		}
		values["query"] = ""
		values["extend"] = ""
		values["payload"] = fstr("{{payloads}}.{{input}}(args).JS()", values)
		if r.QueryState {
			values["query"] = fstr(", query {{ds}}.Expr[", values) + f.typeExpr(cfg.QueryType) + "]"
			values["extend"] = fstr(`payload := {{ds}}.ExtendObj[{{payloads}}.{{name}}Request](
	{{payloads}}.{{input}}(args),
	{{ds}}.F("query", query),
)
`, values)
			values["payload"] = "payload.JS()"
		}
		values["action"] = strconv.Quote("@" + strings.ToLower(string(r.Method)) + "('{{route}}', {" + requestOptions(r.Options) + "})")
		values["route"] = fstr("{{routes}}.RB_", values) + PathToVar(r.Path) + "(" + strings.Join(params, ", ") + ")"
		b.WriteString(fstr(`
func {{name}}({{params}}args {{args}}{{query}}) string {
	{{extend}}return {{ui}}.Fstr({{action}}, map[string]string{
		"route":   {{route}},
		"payload": {{payload}},
	})
}
`, values))
	}
	return f.source(cfg, cfg.Actions, b.String())
}

// requestOptions is the action's options object, the payload a placeholder
func requestOptions(options RequestOptions) string {
	parts := []string{"payload: {{payload}}"}
	if options.RequestCancellation != "" {
		parts = append(parts, "requestCancellation: "+strconv.Quote(options.RequestCancellation))
	}
	if options.NoResend {
		parts = append(parts, "retryMaxCount: 0")
	}
	headers := options.Headers
	if headers == nil {
		headers = map[string]string{}
	}
	encoded, err := json.Marshal(headers)
	if err != nil {
		panic(err)
	}
	parts = append(parts, "headers: "+ui.ACTION_HEADERS_CALL+", "+string(encoded)+")")
	return strings.Join(parts, ", ")
}
