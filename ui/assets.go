package ui

import (
	"embed"
	"net/http"

	"github.com/factorialhq/factor/assets"

	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

//go:embed uiassets
var files embed.FS

// Assets is the kit's browser half, ui.js, presence.js and theme.css, under a content version (see pkg/assets). Mount
// Assets.Handler() at /uiassets/*.
var Assets = assets.New(files, "uiassets")

//go:embed uibundle
var bundleFiles embed.FS

/*
Bundle is what a page needs besides Assets when the app has no Tailwind build of its own: ui.css, Tailwind compiled from
bundle.css with the classes this package and collection render (rebuilt by `just build-ui-css`), and datastar.js, the
free build of Datastar (never Pro: this package is public). Mount Bundle.Handler() at /uibundle/*. Page links both.
*/
var Bundle = assets.New(bundleFiles, "uibundle")

// Router is what MountAssets mounts on: a chi.Router or an *http.ServeMux, the two it knows the patterns of
type Router interface {
	Handle(pattern string, h http.Handler)
}

/*
MountAssets serves Assets under /uiassets/ and Bundle under /uibundle/. An *http.ServeMux gets subtree patterns
("/uiassets/"); any other Router gets chi's wildcard ones ("/uiassets/*"), so a router with other pattern rules mounts
Assets.Handler() and Bundle.Handler() itself.
*/
func MountAssets(r Router) {
	// a ServeMux matches a subtree by its trailing slash, where "/uiassets/*" would be a literal path
	suffix := "*"
	if _, ok := r.(*http.ServeMux); ok {
		suffix = ""
	}
	r.Handle("/uiassets/"+suffix, Assets.Handler())
	r.Handle("/uibundle/"+suffix, Bundle.Handler())
}

type HeadAssetsProps struct {
	// where presence.js posts focus changes, default /presence
	PresenceURL string
	// what the names of the headers ui.actionHeaders sends start with: the server's own prefix, e.g.
	// web.DefaultHeaderPrefix (pkg/web). Required, HeadAssets panics without it: bare names reach no server, so a
	// FormModal would never close.
	HeaderPrefix string
}

/*
HeadAssets is the kit's stylesheet and scripts, for a page's <head>: the default theme, then ui.js and presence.js. Put it
before Datastar's own script, which runs what the components render, and before a stylesheet that overrides the
theme's variables.
*/
func HeadAssets(props HeadAssetsProps) Node {
	if props.HeaderPrefix == "" {
		panic("HeadAssetsProps must have a HeaderPrefix")
	}
	return Group{
		Theme(),
		Script(Src(Assets.URL("/uiassets/ui.js")), Data("header-prefix", props.HeaderPrefix)),
		Script(Src(Assets.URL("/uiassets/presence.js")), If(props.PresenceURL != "", Data("presence-url", props.PresenceURL))),
	}
}

// Theme is the default theme's stylesheet alone, for a page that renders the kit's markup but runs none of its scripts
func Theme() Node {
	return Link(Rel("stylesheet"), Href(Assets.URL("/uiassets/theme.css")))
}
