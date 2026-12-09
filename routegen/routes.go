package routegen

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

func quote(s string) string {
	return strconv.Quote(s)
}

// genRoutes is a constant and a builder for each path routes name
func genRoutes(cfg Config, routes []Route) []byte {
	paths := []string{}
	for _, r := range routes {
		if r.Path != "" {
			paths = append(paths, r.Path)
		}
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)

	f := newFile()
	var b strings.Builder
	names := map[string]string{}
	for _, path := range paths {
		name := PathToVar(path)
		if other, ok := names[name]; ok {
			panic(fmt.Sprintf("the paths %s and %s are both named %s", other, path, name))
		}
		names[name] = path
		format, params := PathParams(path)
		b.WriteString(fstr("\nconst R_{{name}} = {{path}}\n", map[string]string{"name": name, "path": quote(path)}))
		if len(params) == 0 {
			b.WriteString(fstr("\nfunc RB_{{name}}() string {\n\treturn {{path}}\n}\n", map[string]string{"name": name, "path": quote(path)}))
			continue
		}
		fmtName := f.use(Package{Path: "fmt"})
		b.WriteString(fstr("\nfunc RB_{{name}}({{params}} string) string {\n\treturn {{fmt}}.Sprintf({{format}}, {{args}})\n}\n",
			map[string]string{
				"name": name, "params": strings.Join(params, ", "), "fmt": fmtName, "format": quote(format),
				"args": strings.Join(params, ", "),
			}))
	}
	return f.source(cfg, cfg.Routes, b.String())
}
