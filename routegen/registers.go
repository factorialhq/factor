package routegen

import (
	"fmt"
	"strings"
)

// genRegisters is the function mounting each route that has a Mount, in the order of routes
func genRegisters(cfg Config, reg Registers, routes []Route) []byte {
	if reg.Package.Path == "" || reg.Func == "" || reg.Router == "" || reg.App == "" || reg.Handlers == "" {
		panic("Registers needs a Package, Func, Router, App and Handlers")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\nfunc %s(%s) {\n", reg.Func, reg.Params)
	for _, r := range routes {
		if r.Mount == nil {
			continue
		}
		if r.Path == "" || r.Method == "" {
			panic(fmt.Sprintf("a route with the handler %s needs a path and a method", r.Mount.Handler))
		}
		method := strings.ToUpper(string(r.Method[:1])) + strings.ToLower(string(r.Method[1:]))
		fmt.Fprintf(&b, "\t%s.%s(%q, %s)\n", reg.Router, method, r.Path, reg.mount(r))
	}
	b.WriteString("}\n")
	body := b.String()

	f := newFile()
	for _, p := range reg.Imports {
		f.use(p)
	}
	return f.source(cfg, reg.Package, body)
}

// mount is the Go expression mounted for r, see Mount
func (reg Registers) mount(r Route) string {
	m := r.Mount
	middleware, ok := reg.Middleware[m.Middleware]
	if !ok {
		panic(fmt.Sprintf("%s %s: no middleware for the kind %q, add it to Registers.Middleware", r.Method, r.Path, m.Middleware))
	}
	if m.Handler == "" {
		panic(fmt.Sprintf("%s %s: its Mount has no Handler", r.Method, r.Path))
	}
	handler := reg.Handlers + "." + m.Handler
	if m.DataFunc != "" {
		if reg.Data == "" {
			panic(fmt.Sprintf("%s %s: its Mount has a DataFunc but Registers.Data is unset", r.Method, r.Path))
		}
		handler += "(" + reg.Data + "." + m.DataFunc + ")"
	}
	if m.Permission != "" {
		handler = reg.Permission + m.Permission + ", " + handler
	}
	return reg.App + "." + middleware + "(" + handler + ")"
}
