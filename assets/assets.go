/*
Package assets serves embedded static files under a content-derived version, cache busted without a build step.

The version is a digest of the embedded bytes, not the git commit. That makes it correct by
construction for every way a binary gets built — a dirty tree, `go run`, `go test`, a rollback — with
nothing to stamp, configure, or keep in sync. A commit-derived version has to be pinned at link time
and is a lie whenever the working tree differs from HEAD, which matters because the version is half
of an `immutable, max-age=31536000` promise: serve two different builds under one version and every
browser that saw the first is stuck with it for a year, with no way for the server to take it back.

Deriving it also means two deploys with identical assets share a version, so the browser keeps its
cache instead of re-downloading everything to learn nothing changed.

A Set built from an fs.FS whose files live under dir serves them at /<dir>/<path> and at
/<dir>/v/<version>/<path>:

	//go:embed public
	var files embed.FS
	var Public = assets.New(files, "public")

	r.Handle("/public/*", Public.Handler())
	h.Script(h.Src(Public.URL("/public/app.js")))
*/
package assets

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"sort"
	"strings"
)

type Set struct {
	fsys fs.FS
	// "/<dir>/"
	base string
	// "/<dir>/v/"
	prefix  string
	version string
	etags   map[string]string
}

// New hashes every file under dir in fsys. It panics if fsys can't be read, which for an embed.FS is a build bug
func New(fsys fs.FS, dir string) *Set {
	dir = strings.Trim(dir, "/")
	s := &Set{fsys: fsys, base: "/" + dir + "/", prefix: "/" + dir + "/v/"}
	s.version, s.etags = digest(fsys, dir)
	return s
}

// Version identifies the asset bytes. It is safe to splice into a URL path: hex only.
func (s *Set) Version() string { return s.version }

/*
URL moves a /<dir>/ path under the current version prefix.

The version is a path segment rather than a ?v= query on purpose. A module's import specifier
resolves against the URL the module itself was loaded from, so app.js served as
/public/v/abc/app.js resolves "./lib.js" to /public/v/abc/lib.js — the exact URL the page asks for.
One URL means one module record, so a module imported both from the page and from another module
initialises once. A query buster cannot do that alone; it needs an import map.

It also means relative url() references inherit the prefix for free, so a stylesheet's fonts get cache
busted without the CSS knowing anything about versions.
*/
func (s *Set) URL(path string) string {
	rest, ok := strings.CutPrefix(path, s.base)
	if !ok {
		// Caller error, and a silent one otherwise: TrimPrefix would happily emit
		// /public/v/<version>/favicon.svg for a path that is not served from here at all.
		panic("assets.URL: not a " + s.base + " path: " + path)
	}
	return s.prefix + s.version + "/" + rest
}

/*
ETag returns the entity tag for a /<dir>/ path, or "" if there is no such file.

Unversioned and stale-version URLs are served no-cache, and embedded files carry no modification time
for http.ServeContent to fall back on, so without this every such request re-downloads the whole file.
*/
func (s *Set) ETag(path string) string { return s.etags[path] }

/*
Handler serves /<dir>/v/<version>/<path> as well as plain /<dir>/<path>, mapping both onto the same
file and differing only in how long the browser may keep it. Mount it at /<dir>/*.

A URL carrying the current version can only ever mean these bytes, so it is immutable for a
year. Anything else — an unversioned path, or a version from an older deploy still sitting in a page
someone left open — gets the current bytes with no-cache rather than a 404, so a stale client heals
on its next load instead of breaking.

The immutable promise is made only for a file that actually exists. net/http already strips
Cache-Control from its own error responses (since Go 1.23, gated on the go directive in go.mod
via GODEBUG=httpservecontentkeepheaders), but a cached 404 is unrecoverable — no browser will ask
again for a year — so this does not lean on a default that a go.mod edit could flip back.
*/
func (s *Set) Handler() http.Handler {
	files := http.FileServer(http.FS(s.fsys))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		version, assetPath := s.SplitVersion(r.URL.Path)

		etag := s.ETag(assetPath)
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		if etag != "" && version == s.version {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}

		// every file has an ETag, so none means no such file: a directory included, which FileServer would list
		if etag == "" {
			http.NotFound(w, r)
			return
		}

		if assetPath != r.URL.Path {
			// The file system has no idea about versions; hand it the real path. RawPath goes too,
			// or URL.EscapedPath() keeps reporting the versioned spelling.
			strippedURL := *r.URL
			strippedURL.Path = assetPath
			strippedURL.RawPath = ""
			strippedReq := *r
			strippedReq.URL = &strippedURL
			r = &strippedReq
		}
		files.ServeHTTP(w, r)
	})
}

/*
SplitVersion pulls the version segment out of /<dir>/v/<version>/<rest>, returning the version
and the plain /<dir>/<rest> path. A path without one comes back unchanged with an empty version.
*/
func (s *Set) SplitVersion(urlPath string) (string, string) {
	rest, ok := strings.CutPrefix(urlPath, s.prefix)
	if !ok {
		return "", urlPath
	}
	version, path, ok := strings.Cut(rest, "/")
	if !ok || version == "" {
		return "", urlPath
	}
	return version, s.base + path
}

/*
digest hashes every file under dir, returning one version for the tree and one entity tag per file.
Paths are sorted and both path and contents feed the hash, so a rename alone still changes the
version.
*/
func digest(fsys fs.FS, dir string) (string, map[string]string) {
	paths := []string{}
	err := fs.WalkDir(fsys, dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		panic("assets: walking " + dir + ": " + err.Error())
	}
	sort.Strings(paths)

	tree := sha256.New()
	tags := make(map[string]string, len(paths))
	for _, path := range paths {
		contents, err := fs.ReadFile(fsys, path)
		if err != nil {
			panic("assets: reading " + path + ": " + err.Error())
		}
		file := sha256.Sum256(contents)
		tree.Write([]byte(path))
		tree.Write(file[:])
		// Keyed by URL path, which is what the handler has
		tags["/"+path] = `"` + hex.EncodeToString(file[:8]) + `"`
	}
	return hex.EncodeToString(tree.Sum(nil)[:6]), tags
}
