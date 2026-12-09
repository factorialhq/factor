package routegen

import (
	"fmt"
	"strings"
)

// genRegisters is the function mounting each route that has a Handler, in the order of routes
func genRegisters(cfg Config, reg Registers, routes []Route) []byte {
	if reg.Package.Path == "" || reg.Func == "" || reg.Router == "" {
		panic("Registers needs a Package, Func and Router")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\nfunc %s(%s) {\n", reg.Func, reg.Params)
	for _, r := range routes {
		if r.Handler == "" {
			continue
		}
		if r.Path == "" || r.Method == "" {
			panic(fmt.Sprintf("a route with the handler %s needs a path and a method", r.Handler))
		}
		method := strings.ToUpper(string(r.Method[:1])) + strings.ToLower(string(r.Method[1:]))
		fmt.Fprintf(&b, "\t%s.%s(%q, %s)\n", reg.Router, method, r.Path, r.Handler)
	}
	b.WriteString("}\n")
	body := b.String()

	f := newFile()
	for _, p := range reg.Imports {
		f.use(p)
	}
	return f.source(cfg, reg.Package, body)
}
