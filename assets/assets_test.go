package assets

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func testSet() *Set {
	return New(fstest.MapFS{
		"public/app.js":       {Data: []byte("import './lib.js'")},
		"public/lib.js":       {Data: []byte("export const x = 1")},
		"public/fonts/x.woff": {Data: []byte("font")},
	}, "public")
}

func get(t *testing.T, s *Set, path string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		request.Header.Set(header[i], header[i+1])
	}
	recorder := httptest.NewRecorder()
	s.Handler().ServeHTTP(recorder, request)
	return recorder
}

func TestVersionChangesWithContentsAndNames(t *testing.T) {
	t.Parallel()
	a := New(fstest.MapFS{"public/a.js": {Data: []byte("1")}}, "public")
	if a.Version() != New(fstest.MapFS{"public/a.js": {Data: []byte("1")}}, "public").Version() {
		t.Fatal("same bytes, different version")
	}
	if a.Version() == New(fstest.MapFS{"public/a.js": {Data: []byte("2")}}, "public").Version() {
		t.Fatal("different contents, same version")
	}
	if a.Version() == New(fstest.MapFS{"public/b.js": {Data: []byte("1")}}, "public").Version() {
		t.Fatal("a rename alone must change the version")
	}
}

func TestURL(t *testing.T) {
	t.Parallel()
	s := testSet()
	if got, want := s.URL("/public/fonts/x.woff"), "/public/v/"+s.Version()+"/fonts/x.woff"; got != want {
		t.Fatalf("URL = %q, want %q", got, want)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("URL of a path outside the set must panic")
		}
	}()
	s.URL("/static/app.js")
}

func TestCurrentVersionIsImmutable(t *testing.T) {
	t.Parallel()
	s := testSet()
	response := get(t, s, s.URL("/public/app.js"))
	if response.Code != http.StatusOK || response.Body.String() != "import './lib.js'" {
		t.Fatalf("status %d body %q", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Cache-Control"); !strings.Contains(got, "immutable") {
		t.Fatalf("Cache-Control %q, want immutable", got)
	}
}

func TestStaleAndUnversionedPathsServeCurrentBytesNoCache(t *testing.T) {
	t.Parallel()
	s := testSet()
	for _, path := range []string{"/public/v/someolddeploy/app.js", "/public/app.js"} {
		response := get(t, s, path)
		if response.Code != http.StatusOK || response.Body.String() != "import './lib.js'" {
			t.Fatalf("GET %s: status %d body %q", path, response.Code, response.Body.String())
		}
		if got := response.Header().Get("Cache-Control"); got != "no-cache" {
			t.Errorf("GET %s: Cache-Control %q, want no-cache", path, got)
		}
	}
}

// a cached 404 is unrecoverable: no browser asks again for a year
func TestMissingFileIsNotImmutable(t *testing.T) {
	t.Parallel()
	s := testSet()
	response := get(t, s, s.URL("/public/missing.js"))
	if response.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", response.Code)
	}
	if got := response.Header().Get("Cache-Control"); strings.Contains(got, "immutable") {
		t.Fatalf("Cache-Control %q on a 404", got)
	}
}

func TestDirectoriesAreNotListed(t *testing.T) {
	t.Parallel()
	s := testSet()
	for _, path := range []string{"/public/", "/public/fonts", "/public/fonts/", s.URL("/public/fonts/")} {
		if response := get(t, s, path); response.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", path, response.Code)
		}
	}
}

func TestRevalidationIsA304(t *testing.T) {
	t.Parallel()
	s := testSet()
	etag := get(t, s, "/public/app.js").Header().Get("ETag")
	if etag == "" {
		t.Fatal("no ETag")
	}
	if response := get(t, s, "/public/app.js", "If-None-Match", etag); response.Code != http.StatusNotModified {
		t.Fatalf("status %d, want 304", response.Code)
	}
}

func TestVersionSegmentCannotEscape(t *testing.T) {
	t.Parallel()
	s := testSet()
	for _, path := range []string{
		"/public/v/" + s.Version() + "/../../../etc/passwd",
		"/public/v/../../etc/passwd",
		"/public/../../etc/passwd",
	} {
		response := get(t, s, path)
		if response.Code == http.StatusOK {
			t.Errorf("GET %s returned 200", path)
		}
		if got := response.Header().Get("Cache-Control"); strings.Contains(got, "immutable") {
			t.Errorf("GET %s served %q", path, got)
		}
	}
}

func TestSplitVersion(t *testing.T) {
	t.Parallel()
	s := testSet()
	cases := []struct {
		urlPath     string
		wantVersion string
		wantPath    string
	}{
		{"/public/v/abc123/app.js", "abc123", "/public/app.js"},
		{"/public/v/abc123/fonts/x.woff2", "abc123", "/public/fonts/x.woff2"},
		{"/public/app.js", "", "/public/app.js"},
		// Malformed prefixes stay untouched rather than being read as a version: the FileServer then
		// 404s them, which is what they deserve.
		{"/public/v/", "", "/public/v/"},
		{"/public/v/abc123", "", "/public/v/abc123"},
		{"/public/v//app.js", "", "/public/v//app.js"},
		{"/public/v", "", "/public/v"},
	}
	for _, test := range cases {
		version, path := s.SplitVersion(test.urlPath)
		if version != test.wantVersion || path != test.wantPath {
			t.Errorf("SplitVersion(%q) = (%q, %q), want (%q, %q)",
				test.urlPath, version, path, test.wantVersion, test.wantPath)
		}
	}
}
