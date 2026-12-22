package app

import (
	"net/http"

	"github.com/factorialhq/factor/ui"
	"github.com/factorialhq/factor/web"

	"github.com/google/uuid"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

/*
Every page is pkg/ui's layout (ui.Page): its stylesheet and Datastar's script, which the router serves from the
binary (ui.MountAssets), and for a signed-in user a navigation bar, Home, Notes, API keys and Sign out. Sign-in's pages have no
bar: there is nowhere to go before signing in.
*/

// page is a page for a browser that isn't signed in: the layout, with no navigation bar
func page(title string, body ...Node) Node {
	return ui.Page(ui.PageProps{Title: title, HeaderPrefix: web.DefaultHeaderPrefix}, body...)
}

// signedInPage is a page of the signed-in app: the layout with its navigation, the link to current (R_HOME, R_NOTES, R_API_KEYS)
// marked as the page's, none for ""
func signedInPage(title string, current string, body ...Node) Node {
	links := []ui.NavLink{{Label: "Home", Href: R_HOME}, {Label: "Notes", Href: R_NOTES}, {Label: "API keys", Href: R_API_KEYS}}
	for i := range links {
		links[i].Current = links[i].Href == current
	}
	return ui.Page(ui.PageProps{
		Title:        title,
		HeaderPrefix: web.DefaultHeaderPrefix,
		Links:        links,
		// POST only, see mountLogin
		SignOut: FormEl(Method("post"), Action(R_LOGOUT),
			Button(Type("submit"), Class("cursor-pointer text-sm text-muted transition-colors hover:text-fg"), Text("Sign out"))),
	}, body...)
}

// errorPage says msg, in the signed-in layout when the request's login session signed it in (resolveScope)
func errorPage(r *http.Request, msg string) Node {
	body := P(Role("alert"), Text(msg))
	if ScopeFrom(r.Context()).User.Id != uuid.Nil {
		return signedInPage("Error", "", body)
	}
	return page("Error", body)
}
