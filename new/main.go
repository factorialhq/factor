/*
Command new makes a new app from the scaffold: sign-in, orgs, migrations and tests on pgtestdb, on these packages.

	go run github.com/factorialhq/factor/new@<version> [-version v] [-tidy=false] <module path> [dir]

It copies the app embedded in _scaffold into dir (by default the module path's last element), which must be empty or
missing, and names it after the module path: the module and its imports, and the scaffold's name, as in its SCAFFOLD_
settings, its scaffold_app database role and its cmd/scaffoldctl, becomes the module's last element (lowercase, _ for anything but letters
and digits). The app requires these packages at the version it was run at, and go mod tidy then writes its go.sum.

In Factorial, _scaffold is a placeholder: the public mirror (internal/pkgmirror) copies Factorial's scaffold/ app
there, its go.mod as go.mod.tmpl so it stays part of this module.
*/
package main

import (
	"bytes"
	"embed"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"unicode/utf8"
)

//go:embed all:_scaffold
var embedded embed.FS

const (
	// packagePrefix is these packages' import path, a module per element after it
	packagePrefix = "github.com/factorialhq/factor/"
	// templateName is the scaffold's name, in its module path and everything named after it
	templateName = "scaffold"
	// goModTemplate is the scaffold's go.mod, under another name so its directory stays part of this module
	goModTemplate = "go.mod.tmpl"
	// templateVersion is the version the scaffold's go.mod requires these packages at, all it needs, until create sets it
	templateVersion = "v0.0.0"
	// maxNameBytes keeps names built on the app's within Postgres' 63 bytes, e.g. pgtestdb's <name>_test<pid>_template
	maxNameBytes = 30
)

func main() {
	flags := flag.NewFlagSet("new", flag.ExitOnError)
	flags.Usage = func() {
		fmt.Fprintf(flags.Output(), "usage: go run %snew@<version> [flags] <module path> [dir]\n", packagePrefix)
		flags.PrintDefaults()
	}
	version := flags.String("version", "", "version of "+packagePrefix+"... the app requires; by default the one this command was run at")
	tidy := flags.Bool("tidy", true, "run go mod tidy in the new app, writing its go.sum (needs the network)")
	_ = flags.Parse(os.Args[1:])
	if flags.NArg() < 1 || flags.NArg() > 2 {
		flags.Usage()
		os.Exit(2)
	}
	modulePath := flags.Arg(0)
	dir := flags.Arg(1)
	if dir == "" {
		dir = lastElement(modulePath)
	}
	if *version == "" {
		*version = ownVersion()
	}
	if *version == "" {
		fail(errors.New("can't tell which version this is: run it as go run " + packagePrefix + "new@<version>, or pass -version"))
	}
	template, err := fs.Sub(embedded, "_scaffold")
	if err != nil {
		fail(err)
	}
	if err := create(template, modulePath, dir, *version); err != nil {
		fail(err)
	}
	if *tidy {
		cmd := exec.Command("go", "mod", "tidy")
		cmd.Dir, cmd.Stdout, cmd.Stderr = dir, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			fail(fmt.Errorf("go mod tidy in %s: %w; the app is there, run it again once that's fixed", dir, err))
		}
	}
	fmt.Printf("%s is in %s: see its .env.example\n", modulePath, dir)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "new:", err)
	os.Exit(1)
}

// ownVersion is the version go run built this command at, "" for a local build
func ownVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	v := info.Main.Version
	if !strings.HasPrefix(v, "v") || strings.Contains(v, "+") {
		return "" // (devel), or a local build stamped from a dirty checkout
	}
	return v
}

var (
	pathElement = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)
	majorSuffix = regexp.MustCompile(`^v[0-9]+$`)
	notNameChar = regexp.MustCompile(`[^a-z0-9]+`)
	// goModRequire is a require on one of these packages in the scaffold's go.mod
	goModRequire = regexp.MustCompile(`(?m)(` + regexp.QuoteMeta(packagePrefix) + `[^ /]+) ` + regexp.QuoteMeta(templateVersion) + `$`)
)

func checkModulePath(modulePath string) error {
	elements := strings.Split(modulePath, "/")
	for _, element := range elements {
		if !pathElement.MatchString(element) || element == "." || element == ".." {
			return fmt.Errorf("%q isn't a module path, like example.com/you/app", modulePath)
		}
	}
	if strings.HasPrefix(modulePath, packagePrefix) || modulePath == templateName {
		return fmt.Errorf("%q is taken: pick your own module path", modulePath)
	}
	return nil
}

// lastElement is modulePath's last element, but for a major version suffix (/v2)
func lastElement(modulePath string) string {
	elements := strings.Split(modulePath, "/")
	if len(elements) > 1 && majorSuffix.MatchString(elements[len(elements)-1]) {
		elements = elements[:len(elements)-1]
	}
	return elements[len(elements)-1]
}

// appName is the app's name in settings, databases and roles: lowercase letters, digits and _, starting with a letter,
// and neither a role prefix Postgres reserves (pg_) nor one of its own databases
func appName(modulePath string) (string, error) {
	name := strings.Trim(notNameChar.ReplaceAllString(strings.ToLower(lastElement(modulePath)), "_"), "_")
	if name == "" {
		return "", fmt.Errorf("%q has no letters or digits to name the app after", modulePath)
	}
	if name[0] >= '0' && name[0] <= '9' || strings.HasPrefix(name+"_", "pg_") ||
		slices.Contains([]string{"postgres", "template0", "template1"}, name) {
		name = "app_" + name
	}
	if len(name) > maxNameBytes {
		name = strings.TrimRight(name[:maxNameBytes], "_")
	}
	return name, nil
}

// create copies template into dir, named after modulePath, requiring these packages at version
func create(template fs.FS, modulePath string, dir string, version string) error {
	if err := checkModulePath(modulePath); err != nil {
		return err
	}
	name, err := appName(modulePath)
	if err != nil {
		return err
	}
	if _, err := fs.Stat(template, goModTemplate); err != nil {
		return fmt.Errorf("this build has no app to copy (%s): run it as go run %snew@<version>", goModTemplate, packagePrefix)
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s isn't empty", dir)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// the module path where it's imported (and in go.mod), the name everywhere else
	rename := strings.NewReplacer(
		"module "+templateName+"\n", "module "+modulePath+"\n",
		`"`+templateName+"/", `"`+modulePath+"/",
		strings.ToUpper(templateName), strings.ToUpper(name),
		templateName, name,
	)
	var goMod []byte
	err = fs.WalkDir(template, ".", func(p string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := fs.ReadFile(template, p)
		if err != nil {
			return err
		}
		if utf8.Valid(content) && bytes.IndexByte(content, 0) < 0 {
			content = []byte(rename.Replace(string(content)))
		}
		if strings.HasSuffix(p, ".go") {
			content = regroupImports(content)
			if content, err = format.Source(content); err != nil {
				return fmt.Errorf("gofmt %s: %w", p, err)
			}
		}
		if p == goModTemplate {
			goMod = content
			return nil
		}
		// a directory can carry the name too, as cmd/scaffoldctl does
		return writeFile(filepath.Join(dir, filepath.FromSlash(strings.ReplaceAll(p, templateName, name))), content)
	})
	if err != nil {
		return err
	}
	goMod = goModRequire.ReplaceAll(goMod, []byte("${1} "+version))
	return writeFile(filepath.Join(dir, "go.mod"), goMod)
}

var (
	routegenHeader = []byte("// Code generated by routegen.")
	importBlock    = regexp.MustCompile(`(?s)\nimport \(\n(.*?)\n\)\n`)
)

// regroupImports lays out the imports of a file routegen wrote as it would in the new module, so the app starts with
// current generated files: routegen puts paths with a dot in their first element after the rest, and the scaffold's own
// path has none. Other files it leaves as they are.
func regroupImports(content []byte) []byte {
	if !bytes.HasPrefix(content, routegenHeader) {
		return content
	}
	block := importBlock.FindSubmatchIndex(content)
	if block == nil {
		return content
	}
	var undotted, dotted []string
	for line := range strings.SplitSeq(string(content[block[2]:block[3]]), "\n") {
		_, path, imports := strings.Cut(line, `"`)
		if !imports {
			continue // the blank line between the groups
		}
		if first, _, _ := strings.Cut(strings.TrimSuffix(path, `"`), "/"); strings.Contains(first, ".") {
			dotted = append(dotted, line)
		} else {
			undotted = append(undotted, line)
		}
	}
	if len(undotted) > 0 && len(dotted) > 0 {
		undotted = append(undotted, "")
	}
	// gofmt, after this, sorts each group
	return slices.Concat(content[:block[2]], []byte(strings.Join(append(undotted, dotted...), "\n")), content[block[3]:])
}

func writeFile(p string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, content, 0o644)
}
