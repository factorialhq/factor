package routegen

import (
	"encoding"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

/*
GoAPICLI generates a command line program's code over the GoAPIClient, which it needs: a subcommand per method of the
client (the routes with a Doc), named from its HTTP method and path, e.g. get-tasks-id-markdown. A route's path
parameters are its positional arguments, in order, and its request's JSON fields are its flags, with -json giving the
whole body instead. The answer prints as indented JSON, or as its bytes for RawResponseTypes. The API key and the
server's domain are KEY=VALUE lines of a config file under the user's home directory, overridden by environment
variables of the same names. The package's Main runs it.
*/
type GoAPICLI struct {
	Package Package
	// Doc is the generated package's doc comment without its slashes
	Doc string
	// Program is the command's name in its usage, e.g. "apicli"
	Program string
	// ConfigFile is the config file's path under the user's home directory, e.g. ".fctl"
	ConfigFile string
	// KeyVar and DomainVar are the config file's keys for the API key and the server's domain, and the environment
	// variables overriding them, e.g. FCTL_API_KEY and FCTL_DOMAIN. A domain is a host with an optional port, served
	// over https unless it's localhost or a loopback address, the rules fctl reads the same file by
	KeyVar, DomainVar string
}

// goAPICLIRuntime is the generated CLI's own code, besides a command per route
const goAPICLIRuntime = `
// IO is what a run reads and writes: os.Stdin, os.Stdout, os.Stderr and os.LookupEnv for a real one
type IO struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	LookupEnv      func(key string) (string, bool)
}

// command calls one route: params are its path parameters, body its request as JSON, nil when it has none
type command struct {
	name, method, path string
	params             []string
	fields             []field
	// hasBody: the route takes a request, sliceBody: a JSON array of them, the flags filling its one element
	hasBody, sliceBody bool
	// decode is the request body as the route's request type, checked before anything is sent
	decode func(body []byte) (any, error)
	run    func(ctx context.Context, c *goapiclient.Client, params []string, request any) (any, error)
}

// field is a request's JSON field, set by the flag of its key. kind is how the flag's value is written: "string" as
// a JSON string, "bool" as a bool flag, "json" as JSON, and "nullable" as null for null, else a JSON string.
type field struct{ key, kind, usage string }

// fieldValue sets its field's JSON in values
type fieldValue struct {
	field
	values map[string]json.RawMessage
}

func (v fieldValue) String() string   { return "" }
func (v fieldValue) IsBoolFlag() bool { return v.kind == "bool" }

func (v fieldValue) Set(s string) error {
	switch {
	case v.kind == "bool":
		b, err := strconv.ParseBool(s)
		if err != nil {
			return err
		}
		v.values[v.key] = json.RawMessage(strconv.FormatBool(b))
	case v.kind == "json":
		if !json.Valid([]byte(s)) {
			return errors.New("not valid JSON")
		}
		v.values[v.key] = json.RawMessage(s)
	case v.kind == "nullable" && s == "null":
		v.values[v.key] = json.RawMessage(s)
	default:
		encoded, err := json.Marshal(s)
		if err != nil {
			return err
		}
		v.values[v.key] = encoded
	}
	return nil
}

/*
Main runs the command args name, args being the program's arguments without its own name, and is its exit code: 0
when it ran, 1 when it failed, such as the API refusing it, and 2 when its arguments are wrong
*/
func Main(ctx context.Context, args []string, sys IO) int {
	global := flag.NewFlagSet(program, flag.ContinueOnError)
	global.SetOutput(sys.Stderr)
	configPath := global.String("config", "", "the config ` + "`file`" + `, by default ~/"+configFile)
	global.Usage = func() { usage(sys.Stderr, global) }
	if err := global.Parse(args); err != nil {
		return parseExit(err)
	}
	if global.NArg() == 0 {
		usage(sys.Stderr, global)
		return 2
	}
	if global.Arg(0) == "help" {
		usage(sys.Stderr, global)
		return 0
	}
	i := slices.IndexFunc(commands, func(c command) bool { return c.name == global.Arg(0) })
	if i < 0 {
		fmt.Fprintf(sys.Stderr, "%s: no command %q, see %s help\n", program, global.Arg(0), program)
		return 2
	}
	cmd := commands[i]

	flags := flag.NewFlagSet(program+" "+cmd.name, flag.ContinueOnError)
	flags.SetOutput(sys.Stderr)
	values := map[string]json.RawMessage{}
	var raw *string
	if cmd.hasBody {
		raw = flags.String("json", "", "the whole request ` + "`body`" + ` as JSON instead of the field flags, - to read it from stdin")
		for _, f := range cmd.fields {
			flags.Var(fieldValue{f, values}, f.key, f.usage)
		}
	}
	flags.Usage = func() {
		args := ""
		for _, p := range cmd.params {
			args += " <" + p + ">"
		}
		fmt.Fprintf(sys.Stderr, "usage: %s %s [flags]%s\n\n%s %s\n", program, cmd.name, args, cmd.method, cmd.path)
		if cmd.sliceBody {
			fmt.Fprintln(sys.Stderr, "\nThe body is an array: the flags fill its one element, -json takes an array or one object.")
		}
		flags.PrintDefaults()
	}
	if err := flags.Parse(global.Args()[1:]); err != nil {
		return parseExit(err)
	}
	if flags.NArg() != len(cmd.params) {
		fmt.Fprintf(sys.Stderr, "%s takes %d arguments, got %d\n", cmd.name, len(cmd.params), flags.NArg())
		flags.Usage()
		return 2
	}
	var request any
	if cmd.hasBody {
		body, err := cmd.body(*raw, values, sys.Stdin)
		if err == nil {
			request, err = cmd.decode(body)
		}
		if err != nil {
			fmt.Fprintf(sys.Stderr, "%s: %v\n", program, err)
			return 2
		}
	}
	client, domainSource, err := newClient(*configPath, sys.LookupEnv)
	if err != nil {
		fmt.Fprintf(sys.Stderr, "%s: %v\n", program, err)
		return 2
	}
	// a write says where it goes first, as fctl's do, so stdout stays the answer
	if cmd.method != "GET" {
		fmt.Fprintf(sys.Stderr, "Writing to %s (%s from %s)\n", client.BaseURL, domainVar, domainSource)
	}

	out, err := cmd.run(ctx, client, flags.Args(), request)
	if err != nil {
		// the error can carry the server's answer, an API refusal's body
		_ = writeServerText(sys.Stderr, fmt.Sprintf("%s: %v\n", program, err))
		return 1
	}
	if b, ok := out.([]byte); ok {
		err = writeServerText(sys.Stdout, string(b))
	} else {
		var encoded []byte
		if encoded, err = json.MarshalIndent(out, "", "  "); err == nil {
			err = writeServerText(sys.Stdout, string(encoded)+"\n")
		}
	}
	if err != nil {
		fmt.Fprintf(sys.Stderr, "%s: %v\n", program, err)
		return 1
	}
	return 0
}

// isTerminal is whether w is a terminal. A writer can also claim to be one with a Terminal() bool method, as tests do.
func isTerminal(w io.Writer) bool {
	if t, ok := w.(interface{ Terminal() bool }); ok {
		return t.Terminal()
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// writeServerText writes text from the server to w. On a terminal its control characters other than newline and tab
// print as \u001b-style text, so it can't recolor the screen, hide what was printed or set the clipboard, as fctl's
// output does; piped and redirected output stays byte-exact.
func writeServerText(w io.Writer, s string) error {
	if isTerminal(w) && strings.IndexFunc(s, escapedControl) >= 0 {
		var b strings.Builder
		for _, r := range s {
			if escapedControl(r) {
				fmt.Fprintf(&b, "\\u%04x", r)
			} else {
				b.WriteRune(r)
			}
		}
		s = b.String()
	}
	_, err := io.WriteString(w, s)
	return err
}

func escapedControl(r rune) bool { return r != '\n' && r != '\t' && unicode.IsControl(r) }

// parseExit is the exit code of a flag parse error: help asked for isn't one
func parseExit(err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	return 2
}

func usage(w io.Writer, global *flag.FlagSet) {
	fmt.Fprintf(w, "usage: %s [-config file] <command> [flags] [path parameters]\n\n", program)
	fmt.Fprintf(w, "Set %s and %s as KEY=VALUE lines in ~/%s, or in the environment, which overrides the file.\n", keyVar, domainVar, configFile)
	fmt.Fprintf(w, "A domain is https unless it's localhost or a loopback address.\n")
	fmt.Fprintf(w, "Write commands print the target URL to stderr before sending.\n")
	fmt.Fprintf(w, "%s <command> -h lists a command's flags.\n\n", program)
	global.PrintDefaults()
	fmt.Fprintln(w, "\nCommands:")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, c := range commands {
		fmt.Fprintf(tw, "  %s\t%s %s\n", c.name, c.method, c.path)
	}
	_ = tw.Flush()
}

// body is the request as JSON: raw, or stdin for "-", else the flags' fields
func (cmd command) body(raw string, values map[string]json.RawMessage, stdin io.Reader) ([]byte, error) {
	if raw == "" {
		obj, err := json.Marshal(values)
		if err != nil || !cmd.sliceBody {
			return obj, err
		}
		return append(append([]byte("["), obj...), ']'), nil
	}
	if len(values) > 0 {
		return nil, errors.New("-json is the whole body: leave out the field flags")
	}
	body := []byte(raw)
	if raw == "-" {
		var err error
		if body, err = io.ReadAll(stdin); err != nil {
			return nil, err
		}
	}
	if trimmed := bytes.TrimSpace(body); cmd.sliceBody && bytes.HasPrefix(trimmed, []byte("{")) {
		return append(append([]byte("["), trimmed...), ']'), nil
	}
	return body, nil
}

// decodeBody is a request body as T, refusing fields T doesn't have
func decodeBody[T any](body []byte) (any, error) {
	var out T
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&out); err != nil {
		return nil, fmt.Errorf("reading the request body: %w", err)
	}
	return out, nil
}

// result is a client method's answer as any
func result[T any](out T, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return out, nil
}

/*
newClient calls the API the config file at path (the default one when "") and the environment name, and says where
its domain came from: "env" or the file. These are fctl's config rules (fctl/cli/cli_config.go), so one file works
for both: change them together.
*/
func newClient(path string, lookupEnv func(string) (string, bool)) (*goapiclient.Client, string, error) {
	explicit := path != ""
	source := path
	if !explicit {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, "", err
		}
		path, source = filepath.Join(home, configFile), "~/"+configFile
	}
	values := map[string]string{}
	contents, err := os.ReadFile(path)
	if err != nil && (explicit || !errors.Is(err, fs.ErrNotExist)) {
		return nil, "", err
	}
	for i, line := range strings.Split(string(contents), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, "", fmt.Errorf("%s:%d: each line should be KEY=VALUE", path, i+1)
		}
		values[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}
	// the environment's LOCAL_DEV is the server's, the file's a stale one
	if _, ok := values["LOCAL_DEV"]; ok {
		return nil, "", fmt.Errorf("LOCAL_DEV is no longer used, remove it from %s: a localhost or loopback %s uses http", path, domainVar)
	}
	domainSource := source
	for _, key := range []string{keyVar, domainVar} {
		if v, ok := lookupEnv(key); ok && strings.TrimSpace(v) != "" {
			values[key] = strings.TrimSpace(v)
			if key == domainVar {
				domainSource = "env"
			}
		}
		if values[key] == "" {
			return nil, "", fmt.Errorf("%s missing: set it in %s or the environment", key, path)
		}
	}
	return &goapiclient.Client{BaseURL: baseURL(values[domainVar]), APIKey: values[keyVar]}, domainSource, nil
}

// baseURL is a domain's URL as fctl makes it: https, unless it's local, so the key never goes to another host in the clear
func baseURL(domain string) string {
	host, _, err := net.SplitHostPort(domain)
	if err != nil {
		host = strings.Trim(domain, "[]")
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if ip := net.ParseIP(host); host == "localhost" || strings.HasSuffix(host, ".localhost") || (ip != nil && ip.IsLoopback()) {
		return "http://" + domain
	}
	return "https://" + domain
}
`

// genGoAPICLI is the CLI of the GoAPIClient's routes, its commands ordered as the client's methods
func genGoAPICLI(cfg Config, cli GoAPICLI, routes []Route) []byte {
	if cli.Package.Path == "" || cfg.GoAPIClient == nil {
		panic("GoAPICLI needs a Package and a GoAPIClient")
	}
	for name, v := range map[string]string{"Program": cli.Program, "ConfigFile": cli.ConfigFile, "KeyVar": cli.KeyVar, "DomainVar": cli.DomainVar} {
		if v == "" {
			panic("GoAPICLI needs a " + name)
		}
	}
	f := newFile()
	f.doc = cli.Doc
	for _, std := range []string{"bytes", "context", "encoding/json", "errors", "flag", "fmt", "io", "io/fs", "net", "os", "path/filepath", "slices", "strconv", "strings", "text/tabwriter", "unicode"} {
		f.use(Package{Path: std})
	}
	client := f.use(cfg.GoAPIClient.Package)
	var b strings.Builder
	fmt.Fprintf(&b, "\nconst (\n\tprogram = %q\n\tconfigFile = %q\n\tkeyVar = %q\n\tdomainVar = %q\n)\n",
		cli.Program, cli.ConfigFile, cli.KeyVar, cli.DomainVar)
	b.WriteString(strings.ReplaceAll(goAPICLIRuntime, "goapiclient.", client+"."))
	b.WriteString("\nvar commands = []command{\n")
	seen := map[string]string{}
	for _, r := range documentedRoutes(routes) {
		name := goAPICLICommandName(*cfg.GoAPIClient, r)
		if other, ok := seen[name]; ok {
			panic(fmt.Sprintf("the routes %s and %s %s both make the command %s", other, r.Method, r.Path, name))
		}
		seen[name] = string(r.Method) + " " + r.Path
		b.WriteString(goAPICLICommand(f, client, name, goAPIClientMethodName(*cfg.GoAPIClient, r), r))
	}
	b.WriteString("}\n")
	return f.source(cfg, cli.Package, b.String())
}

// goAPICLICommandName is a route's command, its client method's name in kebab case: get-tasks-id-markdown
func goAPICLICommandName(client GoAPIClient, r Route) string {
	parts := []string{strings.ToLower(string(r.Method))}
	for part := range strings.SplitSeq(strings.Trim(strings.TrimPrefix(r.Path, client.TrimPrefix), "/"), "/") {
		if part = strings.ToLower(strings.Trim(part, "{}")); part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "-")
}

// goAPICLICommand is the commands entry calling r through the client's method
func goAPICLICommand(f *file, client, name, method string, r Route) string {
	_, params := PathParams(r.Path)
	args := []string{"ctx"}
	for i := range params {
		args = append(args, fmt.Sprintf("params[%d]", i))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "{\nname: %q, method: %q, path: %q,\n", name, strings.ToUpper(string(r.Method)), r.Path)
	if len(params) > 0 {
		fmt.Fprintf(&b, "params: %#v,\n", params)
	}
	call := "c." + method + "(" + strings.Join(args, ", ")
	run := "return result(" + call + "))"
	if r.Request != nil {
		if r.Request.Kind() == reflect.Slice {
			b.WriteString("sliceBody: true,\n")
		}
		b.WriteString("hasBody: true,\nfields: []field{\n")
		for _, fl := range goAPICLIFields(elem(r.Request)) {
			fmt.Fprintf(&b, "{%q, %q, %q},\n", fl.key, fl.kind, fl.usage)
		}
		request := f.typeExpr(r.Request)
		fmt.Fprintf(&b, "},\ndecode: decodeBody[%s],\n", request)
		run = "return result(" + call + ", request.(" + request + ")))"
	}
	fmt.Fprintf(&b, "run: func(ctx context.Context, c *%s.Client, params []string, request any) (any, error) {\n%s\n},\n},\n", client, run)
	return b.String()
}

type cliField struct{ key, kind, usage string }

var (
	textMarshaler = reflect.TypeFor[encoding.TextMarshaler]()
	jsonMarshaler = reflect.TypeFor[json.Marshaler]()
)

// goAPICLIFields is a request struct's JSON fields, as encoding/json keys them, and how their flags are written
func goAPICLIFields(t reflect.Type) []cliField {
	if t.Kind() != reflect.Struct {
		panic(fmt.Sprintf("a request is a struct or a slice of them, not %s", t))
	}
	var fields []cliField
	for _, field := range exportedFields(t) {
		tag := field.Tag.Get("json")
		key := strings.Split(tag, ",")[0]
		if tag == "-" {
			continue
		}
		if key == "" {
			key = field.Name
		}
		if key == "json" {
			panic(fmt.Sprintf("%s's field %s takes the -json flag's name", t, field.Name))
		}
		fields = append(fields, cliFieldOf(key, field.Type))
	}
	return fields
}

/*
cliFieldOf is a field's flag: a string for a string or a value written as text (a UUID, a time, an enum), a bool flag
for a bool, and JSON otherwise. A field that can be null takes null to clear it: a text one is a string otherwise, any
other one JSON.
*/
func cliFieldOf(key string, t reflect.Type) cliField {
	optional := isOmit(t)
	nullable := t.PkgPath() == "github.com/aarondl/opt/omitnull" || t.PkgPath() == "github.com/aarondl/opt/null"
	for {
		if inner, ok := optInner(t); ok {
			t = inner
		} else if t.Kind() == reflect.Pointer {
			t, nullable = t.Elem(), true
		} else {
			break
		}
	}
	f := cliField{key: key, kind: "json", usage: "`JSON`"}
	isText := t.Implements(textMarshaler) || reflect.PointerTo(t).Implements(textMarshaler)
	switch {
	case isText && t.PkgPath() != "":
		f.kind, f.usage = "string", "`"+t.Name()+"`"
	case t.Implements(jsonMarshaler) || reflect.PointerTo(t).Implements(jsonMarshaler):
	case t.Kind() == reflect.String:
		f.kind, f.usage = "string", "`string`"
	case t.Kind() == reflect.Bool && nullable:
		f.usage = "`bool`"
	case t.Kind() == reflect.Bool:
		f.kind, f.usage = "bool", "a bool"
	case slices.Contains([]reflect.Kind{reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint,
		reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64}, t.Kind()):
		f.usage = "`number`"
	}
	if nullable {
		f.kind = map[string]string{"string": "nullable", "bool": "json", "json": "json"}[f.kind]
		f.usage += ", null clears it"
	}
	if optional {
		f.usage += ", optional"
	}
	return f
}
