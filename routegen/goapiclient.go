package routegen

import (
	"cmp"
	"fmt"
	"go/token"
	"slices"
	"strings"
)

/*
GoAPIClient generates a typed Go client of the routes with a Doc, over net/http: a method per route taking its path parameters and
its Request, and returning its Doc's Response. A route answering a ResponseSchema (or no schema) returns the JSON as a
json.RawMessage, one answering RawResponseTypes the body's bytes. Unset aarondl/opt omit and omitnull fields are left
out of bodies by their omitzero tags, which Generate requires. It imports only the standard library and the packages
of those types.
*/
type GoAPIClient struct {
	Package Package
	// Doc is the generated package's doc comment without its slashes, such as who calls the client: "Package
	// goapiclient is ..."
	Doc string
	// TrimPrefix is left out of the method names, e.g. "/api/v1/": POST /api/v1/tasks/query is PostTasksQuery
	TrimPrefix string
}

// goAPIClientRuntime is the generated client's own code, besides a method per route
const goAPIClientRuntime = `
/*
Client calls the API at BaseURL, such as https://example.com. A body leaves out unset omit and omitnull fields, and also
set omit ones holding a nil slice, map or pointer (aarondl/opt's IsZero): send an empty slice as []T{}, not nil.
*/
type Client struct {
	BaseURL string
	// APIKey, when set, is sent as a bearer token
	APIKey string
	// HTTPClient sends the requests, defaultHTTPClient when nil
	HTTPClient *http.Client
}

/*
defaultHTTPClient gives up when an answer hasn't started within a minute, leaving how long a download may take to the
call's context, and won't follow a redirect from https to http, which would send the API key in the clear
*/
var defaultHTTPClient = &http.Client{
	Transport: func() http.RoundTripper {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.ResponseHeaderTimeout = time.Minute
		return t
	}(),
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
			return errors.New("refusing a redirect from https to " + req.URL.Redacted())
		}
		return nil
	},
}

// Error is an answer with a status outside 2xx, and its body
type Error struct {
	Status int
	Body   []byte
}

func (e *Error) Error() string {
	return fmt.Sprintf("%d %s: %s", e.Status, http.StatusText(e.Status), bytes.TrimSpace(e.Body))
}

// do sends a request to path, with body as JSON unless it's nil, and is the answer's body
func (c *Client) do(ctx context.Context, method, path string, body any) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.BaseURL, "/")+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = defaultHTTPClient
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &Error{Status: resp.StatusCode, Body: out}
	}
	return out, nil
}

// decode is a JSON answer as T
func decode[T any](body []byte, err error) (T, error) {
	var out T
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(body, &out)
	return out, err
}
`

// genGoAPIClient is the client of the routes with a Doc, its methods ordered by path and method
func genGoAPIClient(cfg Config, client GoAPIClient, routes []Route) []byte {
	if client.Package.Path == "" {
		panic("GoAPIClient needs a Package")
	}
	f := newFile()
	f.doc = client.Doc
	for _, std := range []string{"bytes", "context", "encoding/json", "errors", "fmt", "io", "net/http", "strings", "time"} {
		f.use(Package{Path: std})
	}
	var b strings.Builder
	b.WriteString(goAPIClientRuntime)
	seen := map[string]string{}
	for _, r := range documentedRoutes(routes) {
		name := goAPIClientMethodName(client, r)
		if other, ok := seen[name]; ok {
			panic(fmt.Sprintf("the routes %s and %s %s both make the client method %s", other, r.Method, r.Path, name))
		}
		seen[name] = string(r.Method) + " " + r.Path
		b.WriteString(goAPIClientMethod(f, name, r))
	}
	return f.source(cfg, client.Package, b.String())
}

// documentedRoutes is the routes with a Doc, the client's methods and the CLI's commands, ordered by path and method
func documentedRoutes(routes []Route) []Route {
	documented := slices.DeleteFunc(slices.Clone(routes), func(r Route) bool { return r.Doc == nil })
	for _, r := range documented {
		if r.Path == "" || r.Method == "" {
			panic(fmt.Sprintf("a documented route needs a path and a method: %q %q", r.Method, r.Path))
		}
	}
	slices.SortFunc(documented, func(a, b Route) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Method, b.Method))
	})
	return documented
}

// goAPIClientMethodName is a route's method on the client: its HTTP method, then its path without the prefix
func goAPIClientMethodName(client GoAPIClient, r Route) string {
	method := strings.ToUpper(string(r.Method[:1])) + strings.ToLower(string(r.Method[1:]))
	return method + PathToVar(strings.TrimPrefix(r.Path, client.TrimPrefix))
}

// goAPIClientMethod is the method calling r
func goAPIClientMethod(f *file, name string, r Route) string {
	format, params := PathParams(r.Path)
	args := []string{"ctx context.Context"}
	pathExpr := quote(format)
	if len(params) > 0 {
		escaped := make([]string, len(params))
		for i, p := range params {
			params[i] = paramName(p)
			args = append(args, params[i]+" string")
			escaped[i] = f.use(Package{Path: "net/url"}) + ".PathEscape(" + params[i] + ")"
		}
		pathExpr = "fmt.Sprintf(" + quote(format) + ", " + strings.Join(escaped, ", ") + ")"
	}
	body := "nil"
	if r.Request != nil {
		args = append(args, "request "+f.typeExpr(r.Request))
		body = "request"
	}
	call := fmt.Sprintf("c.do(ctx, %q, %s, %s)", strings.ToUpper(string(r.Method)), pathExpr, body)

	var result, ret string
	switch {
	case len(r.Doc.RawResponseTypes) > 0:
		result, ret = "[]byte", call
	case r.Doc.Response != nil:
		result = f.typeExpr(r.Doc.Response)
		ret = "decode[" + result + "](" + call + ")"
	default:
		result, ret = "json.RawMessage", "decode[json.RawMessage]("+call+")"
	}
	answer := "decoding its JSON answer"
	if result == "[]byte" {
		answer = "returning its answer's body"
	}
	return fmt.Sprintf("\n// %s calls %s %s, %s\nfunc (c *Client) %s(%s) (%s, error) {\n\treturn %s\n}\n",
		name, strings.ToUpper(string(r.Method)), r.Path, answer, name, strings.Join(args, ", "), result, ret)
}

// paramName is a path parameter as a Go parameter that can't shadow the method's own names
func paramName(p string) string {
	if !isIdent(p) {
		panic(fmt.Sprintf("the path parameter %q isn't a Go name", p))
	}
	if token.IsKeyword(p) || slices.Contains([]string{"c", "ctx", "request", "decode", "fmt", "json", "url"}, p) {
		return p + "Param"
	}
	return p
}
