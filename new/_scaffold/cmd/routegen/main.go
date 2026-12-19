// routegen writes the API's generated code from internal/api's routes: go run ./cmd/routegen from the module root, after
// changing them. --check writes nothing, and fails when a written file isn't what it would write.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"scaffold/internal/api"
)

func main() {
	check := flag.Bool("check", false, "only check that the generated files are current")
	flag.Parse()
	files, err := api.Files()
	if err != nil {
		panic(err)
	}
	stale := false
	for _, path := range slices.Sorted(maps.Keys(files)) {
		if *check {
			current, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(current, files[path]) {
				fmt.Fprintf(os.Stderr, "%s is stale: run go run ./cmd/routegen\n", path)
				stale = true
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			panic(err)
		}
		if err := os.WriteFile(path, files[path], 0o644); err != nil {
			panic(err)
		}
		fmt.Println(path + " generated successfully")
	}
	if stale {
		os.Exit(1)
	}
}
