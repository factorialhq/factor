package ui

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

func TestPage(t *testing.T) {
	t.Parallel()
	html := render(t, Page(PageProps{
		Title:        "Notes",
		HeaderPrefix: "x-app-",
		Links:        []NavLink{{Label: "Home", Href: "/"}, {Label: "Notes", Href: "/notes", Current: true}},
		SignOut:      FormEl(Method("post"), Action("/logout"), Button(Type("submit"), Text("Sign out"))),
		Head:         Link(Rel("icon"), Href("/favicon.svg")),
	}, P(Text("hello"))))
	contains(t, html, "<!doctype html>", "<title>Notes</title>",
		`<link rel="stylesheet" href="`+Bundle.URL("/uibundle/ui.css")+`">`,
		Assets.URL("/uiassets/ui.js"), `data-header-prefix="x-app-"`,
		`<script type="module" src="`+Bundle.URL("/uibundle/datastar.js")+`"></script>`,
		`href="/favicon.svg"`,
		`<a href="/" class="text-sm text-muted transition-colors hover:text-fg">Home</a>`, `aria-current="page" class="text-sm font-semibold text-fg">Notes</a>`,
		`action="/logout"`, "<main", "<p>hello</p></main>")
	// the kit's scripts before Datastar's, which runs what the components render
	if strings.Index(html, "/uiassets/ui.js") > strings.Index(html, "/uibundle/datastar.js") {
		t.Error("ui.js after datastar.js")
	}
	if strings.Count(html, `aria-current="page"`) != 1 {
		t.Error("only the current link is current")
	}

	bare := render(t, Page(PageProps{Title: "Sign in", HeaderPrefix: "x-app-"}, P(Text("hi"))))
	if strings.Contains(bare, "<nav") {
		t.Error("no links and no sign-out: no bar")
	}
}

func TestMountAssets(t *testing.T) {
	t.Parallel()
	for name, r := range map[string]interface {
		Router
		http.Handler
	}{"chi": chi.NewRouter(), "ServeMux": http.NewServeMux()} {
		MountAssets(r)
		for _, url := range []string{Bundle.URL("/uibundle/ui.css"), Bundle.URL("/uibundle/datastar.js"), Assets.URL("/uiassets/ui.js")} {
			res := httptest.NewRecorder()
			r.ServeHTTP(res, httptest.NewRequest(http.MethodGet, url, nil))
			body, _ := io.ReadAll(res.Body)
			if res.Code != http.StatusOK || len(body) == 0 || !strings.Contains(res.Header().Get("Cache-Control"), "immutable") {
				t.Errorf("%s: GET %s = %d, %d bytes, Cache-Control %q", name, url, res.Code, len(body), res.Header().Get("Cache-Control"))
			}
		}
	}
}

// the bundle's classes: the theme's tokens, the components' and the collection's, and Page's own
func TestBundleCSSHasTheKitsClasses(t *testing.T) {
	t.Parallel()
	css, err := os.ReadFile(filepath.Join("uibundle", "ui.css"))
	if err != nil {
		t.Fatal(err)
	}
	for _, class := range []string{".bg-surface", ".text-muted", ".border-border", ".collection-list-row", ".presence-ring", ".presence-label", ".ml-auto", ".ui-page", ".font-semibold", `.hover\:text-fg`, "font-size:13px"} {
		if !bytes.Contains(css, []byte(class)) {
			t.Errorf("uibundle/ui.css has no %s", class)
		}
	}
}

var tailwindVersion = regexp.MustCompile(`^/\*! tailwindcss (v\S+)`)

/*
uibundle/ui.css is what `just build-ui-css` writes now. Skipped without the repo's ./tailwindcss (`just tailwindcss`
installs it), or when that is another version than ui.css's: another version writes other bytes for the same classes.
*/
func TestBundleCSSIsCurrent(t *testing.T) {
	t.Parallel()
	// Tailwind reads these, not the test, so read them too: Go's test cache then reruns the test when one changes
	for _, glob := range []string{"*.go", "*.css", "uiassets/*.js", "collection/*.go", "collection/*.css"} {
		files, err := filepath.Glob(glob)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if _, err := os.ReadFile(file); err != nil {
				t.Fatal(err)
			}
		}
	}
	bin, err := filepath.Abs(filepath.Join("..", "..", "..", "tailwindcss"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("no %s to rebuild uibundle/ui.css with (just tailwindcss)", bin)
	}
	built, err := os.ReadFile(filepath.Join("uibundle", "ui.css"))
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "ui.css")
	if output, err := exec.Command(bin, "-i", "bundle.css", "-o", out, "--minify").CombinedOutput(); err != nil {
		t.Fatalf("tailwindcss: %v\n%s", err, output)
	}
	fresh, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(built, fresh) {
		return
	}
	builtBy, freshBy := tailwindVersion.FindSubmatch(built), tailwindVersion.FindSubmatch(fresh)
	if builtBy != nil && freshBy != nil && !bytes.Equal(builtBy[1], freshBy[1]) {
		t.Skipf("uibundle/ui.css was built by tailwindcss %s, ./tailwindcss is %s", builtBy[1], freshBy[1])
	}
	t.Fatal("uibundle/ui.css is stale: run just build-ui-css")
}

var datastarVersion = regexp.MustCompile(`^// Datastar (v\S+)\n`)

// This package is public, and Datastar Pro's license doesn't let it be: uibundle/datastar.js is the free build, at the
// main app's version (its own copy is Pro), as both run what the components render. The version is only compared where
// there is a main app, so not in the factor mirror.
func TestBundleDatastarIsTheFreeBuild(t *testing.T) {
	t.Parallel()
	bundled, err := os.ReadFile(filepath.Join("uibundle", "datastar.js"))
	if err != nil {
		t.Fatal(err)
	}
	version := datastarVersion.FindSubmatch(bundled)
	if version == nil || bytes.Contains(bundled, []byte("Datastar Pro")) {
		t.Fatal("uibundle/datastar.js isn't the free Datastar build")
	}
	app, err := os.ReadFile(filepath.Join("..", "..", "internal", "publicassets", "public", "datastar.js"))
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(app, append([]byte("// Datastar Pro "), append(version[1], ' ')...)) {
		t.Errorf("uibundle/datastar.js is %s, the main app's is another version: use the free build of the same one", version[1])
	}
}
