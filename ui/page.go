package ui

import (
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// NavLink is one link in Page's navigation bar
type NavLink struct {
	Label string
	Href  string
	// the link is to this page: it shows as current, aria-current="page"
	Current bool
}

type PageProps struct {
	Title string
	// HeadAssets' HeaderPrefix: required, Page panics without it
	HeaderPrefix string
	// HeadAssets' PresenceURL, default /presence
	PresenceURL string
	// the navigation bar's links, left to right
	Links []NavLink
	// the bar's right end, e.g. a sign-out form. No links and no SignOut: no bar
	SignOut Node
	// more of the head, after the kit's own: a favicon, the app's own stylesheet
	Head Node
}

/*
Page is a whole document for an app with no Tailwind build of its own: the head links Bundle's ui.css, HeadAssets and
Bundle's datastar.js, the body is a navigation bar and a main area holding children. Forms, links and lists there
need no classes: page.css styles the elements that have none. Call MountAssets to serve its files.
*/
func Page(props PageProps, children ...Node) Node {
	return Doctype(HTML(Lang("en"),
		Head(
			Meta(Charset("utf-8")),
			Meta(Name("viewport"), Content("width=device-width,initial-scale=1")),
			TitleEl(Text(props.Title)),
			Link(Rel("stylesheet"), Href(Bundle.URL("/uibundle/ui.css"))),
			HeadAssets(HeadAssetsProps{HeaderPrefix: props.HeaderPrefix, PresenceURL: props.PresenceURL}),
			Script(Type("module"), Src(Bundle.URL("/uibundle/datastar.js"))),
			props.Head,
		),
		Body(Class("min-h-screen bg-bg text-fg"),
			If(len(props.Links) > 0 || props.SignOut != nil, pageNav(props.Links, props.SignOut)),
			Main(Class("ui-page px-4 py-6"), Group(children)),
		),
	))
}

func pageNav(links []NavLink, signOut Node) Node {
	items := make(Group, 0, len(links))
	for _, link := range links {
		if link.Current {
			items = append(items, A(Href(link.Href), Aria("current", "page"), Class("text-sm font-semibold text-fg"), Text(link.Label)))
			continue
		}
		items = append(items, A(Href(link.Href), Class("text-sm text-muted transition-colors hover:text-fg"), Text(link.Label)))
	}
	return Header(Class("border-b border-border bg-surface"),
		Nav(Class("flex h-12 items-center gap-4 px-4"), Aria("label", "Main"),
			items,
			If(signOut != nil, Div(Class("ml-auto"), signOut)),
		),
	)
}
