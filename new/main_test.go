package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

// template is a small scaffold: its module, its own imports and these packages', settings, a role and a binary file
func template() fstest.MapFS {
	return fstest.MapFS{
		"go.mod.tmpl":  {Data: []byte("module scaffold\n\ngo 1.27.0\n\nrequire (\n\tgithub.com/google/uuid v1.6.0\n\tgithub.com/factorialhq/factor/auth v0.0.0\n\tgithub.com/factorialhq/factor/perf v0.0.0\n\tgithub.com/factorialhq/factor/psql v0.0.0\n)\n")},
		"go.sum":       {Data: []byte("github.com/google/uuid v1.6.0 h1:x=\n")},
		".env.example": {Data: []byte("SCAFFOLD_DATABASE=scaffold\n")},
		"cmd/server/main.go": {Data: []byte(`package main

import (
	"github.com/factorialhq/factor/auth/login"
	"github.com/factorialhq/factor/psql"
	"scaffold/internal/config"
)

var _ = login.Handler
var _ = psql.Session
var _ = config.Get("SCAFFOLD_PORT")
`)},
		"internal/migrations/schema/app/app_role.sql": {Data: []byte("create role scaffold_app nologin;\n")},
		"internal/app/static/logo.png":                {Data: []byte("\x89PNG\x00scaffold")},
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestCreateRenamesTheScaffold(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "my-notes")
	if err := create(template(), "example.com/acme/my-notes", dir, "v0.3.0"); err != nil {
		t.Fatal(err)
	}

	goMod := read(t, filepath.Join(dir, "go.mod"))
	want := "module example.com/acme/my-notes\n\ngo 1.27.0\n\nrequire (\n\tgithub.com/google/uuid v1.6.0\n" +
		"\tgithub.com/factorialhq/factor/auth v0.3.0\n\tgithub.com/factorialhq/factor/perf v0.3.0\n\tgithub.com/factorialhq/factor/psql v0.3.0\n)\n"
	if goMod != want {
		t.Errorf("go.mod:\n%s\nwant:\n%s", goMod, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod.tmpl")); !os.IsNotExist(err) {
		t.Errorf("go.mod.tmpl copied too: %v", err)
	}

	// imports renamed, and gofmt sorted again: the app's own now sorts first
	wantMain := `package main

import (
	"example.com/acme/my-notes/internal/config"
	"github.com/factorialhq/factor/auth/login"
	"github.com/factorialhq/factor/psql"
)

var _ = login.Handler
var _ = psql.Session
var _ = config.Get("MY_NOTES_PORT")
`
	if got := read(t, filepath.Join(dir, "cmd", "server", "main.go")); got != wantMain {
		t.Errorf("cmd/server/main.go:\n%s\nwant:\n%s", got, wantMain)
	}
	if got := read(t, filepath.Join(dir, ".env.example")); got != "MY_NOTES_DATABASE=my_notes\n" {
		t.Errorf(".env.example: %q", got)
	}
	if got := read(t, filepath.Join(dir, "internal", "migrations", "schema", "app", "app_role.sql")); got != "create role my_notes_app nologin;\n" {
		t.Errorf("app_role.sql: %q", got)
	}
	// binary files are copied as they are
	if got := read(t, filepath.Join(dir, "internal", "app", "static", "logo.png")); got != "\x89PNG\x00scaffold" {
		t.Errorf("logo.png: %q", got)
	}
	if got := read(t, filepath.Join(dir, "go.sum")); got != "github.com/google/uuid v1.6.0 h1:x=\n" {
		t.Errorf("go.sum: %q", got)
	}
}

func TestCreateRefuses(t *testing.T) {
	t.Parallel()
	full := t.TempDir()
	if err := os.WriteFile(filepath.Join(full, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		template   fstest.MapFS
		modulePath string
		dir        string
		err        string
	}{
		{template(), "example.com/app", full, "isn't empty"},
		{template(), "example.com/my app", t.TempDir(), "isn't a module path"},
		{template(), "example.com//app", t.TempDir(), "isn't a module path"},
		{template(), "example.com/../app", t.TempDir(), "isn't a module path"},
		{template(), "github.com/factorialhq/factor/app", t.TempDir(), "is taken"},
		{template(), "example.com/---", t.TempDir(), "no letters or digits"},
		{fstest.MapFS{"README.md": {Data: []byte("placeholder")}}, "example.com/app", t.TempDir(), "no app to copy"},
	} {
		err := create(c.template, c.modulePath, c.dir, "v0.1.0")
		if err == nil || !strings.Contains(err.Error(), c.err) {
			t.Errorf("%s in %s: got %v, want %q", c.modulePath, c.dir, err, c.err)
		}
	}
	if got := read(t, filepath.Join(full, "keep.txt")); got != "keep" {
		t.Errorf("keep.txt: %q", got)
	}
}

func TestAppName(t *testing.T) {
	t.Parallel()
	for modulePath, want := range map[string]string{
		"example.com/notes":                                    "notes",
		"github.com/acme/My-Notes.App":                         "my_notes_app",
		"github.com/acme/notes/v2":                             "notes",
		"example.com/2fa":                                      "app_2fa",
		"example.com/pg-tools":                                 "app_pg_tools",
		"example.com/pg":                                       "app_pg",
		"example.com/pgtools":                                  "pgtools",
		"example.com/postgres":                                 "app_postgres",
		"example.com/a-very-long-name-for-an-app-that-goes-on": "a_very_long_name_for_an_app_th",
	} {
		got, err := appName(modulePath)
		if err != nil || got != want {
			t.Errorf("appName(%q) = %q, %v; want %q", modulePath, got, err, want)
		}
	}
}
