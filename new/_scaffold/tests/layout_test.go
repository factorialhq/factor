package tests

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/factorialhq/factor/ui"
	"scaffold/internal/app"

	"github.com/google/uuid"
)

// expectNavLink checks the bar in w links href as label, marked as the page's just when current
func expectNavLink(t *testing.T, w *httptest.ResponseRecorder, href string, label string, current bool) {
	t.Helper()
	link := regexp.MustCompile(`<a href="` + regexp.QuoteMeta(href) + `"([^>]*)>` + regexp.QuoteMeta(label) + `</a>`).
		FindStringSubmatch(w.Body.String())
	if link == nil {
		t.Errorf("want a link to %s, %q, in the bar: %s", href, label, w.Body.String())
		return
	}
	if marked := strings.Contains(link[1], `aria-current="page"`); marked != current {
		t.Errorf("link to %s: want marked as the page's %t, got %t", href, current, marked)
	}
}

// every page is the ui package's layout, with its stylesheet and Datastar; a signed-in one has the bar, Home, Notes,
// API keys and Sign out, and sign-in's pages none
func TestLayout(t *testing.T) {
	t.Parallel()
	handler, pool := newOrgApp(t)
	ada := user(t, pool, USER_EMAIL)
	acme := newOrg(t, pool, "Acme", "editor", app.NotesRead, app.NotesWrite)
	acme.addMember(t, pool, ada)
	id := acme.addNote(t, pool, "Plan", "body")
	b := signIn(t, handler, pool, USER_EMAIL, acme.id)
	layout := []string{"<!doctype html>", `href="` + ui.Bundle.URL("/uibundle/ui.css") + `"`,
		`src="` + ui.Bundle.URL("/uibundle/datastar.js") + `"`, "<main"}
	signOut := `<form method="post" action="` + app.R_LOGOUT + `">`

	for _, c := range []struct {
		path    string
		status  int
		current string
	}{
		{app.R_HOME, http.StatusOK, app.R_HOME},
		{app.R_NOTES, http.StatusOK, app.R_NOTES},
		{app.R_API_KEYS, http.StatusOK, app.R_API_KEYS},
		{app.R_NOTE_NEW, http.StatusOK, ""},
		{notePath(app.R_NOTE, id), http.StatusOK, ""},
		// an error page too, signed in
		{notePath(app.R_NOTE, uuid.Must(uuid.NewV7())), http.StatusNotFound, ""},
	} {
		w := b.do(http.MethodGet, c.path, nil)
		for _, want := range append(layout, `<nav`, signOut, ">Sign out</button>") {
			expect(t, w, c.status, "", want)
		}
		expectNavLink(t, w, app.R_HOME, "Home", c.current == app.R_HOME)
		expectNavLink(t, w, app.R_NOTES, "Notes", c.current == app.R_NOTES)
		expectNavLink(t, w, app.R_API_KEYS, "API keys", c.current == app.R_API_KEYS)
	}
	// a write's page, the form again saying what's wrong
	invalid := b.do(http.MethodPost, app.R_NOTE_NEW, noteValues("", "body"))
	expect(t, invalid, http.StatusUnprocessableEntity, "", "<nav")
	expectNavLink(t, invalid, app.R_NOTES, "Notes", false)

	signedOut := newBrowser(t, handler)
	for _, path := range []string{app.R_LOGIN, app.R_PASSWORD_LOGIN, app.R_SIGNUP} {
		w := signedOut.do(http.MethodGet, path, nil)
		for _, want := range layout {
			expect(t, w, http.StatusOK, "", want)
		}
		if strings.Contains(w.Body.String(), "<nav") {
			t.Errorf("%s: want no bar signed out: %s", path, w.Body.String())
		}
	}
}

// the layout's stylesheet and scripts are served from the binary
func TestAssetsServed(t *testing.T) {
	t.Parallel()
	handler, _ := newApp(t, nil)
	for url, want := range map[string]string{
		ui.Bundle.URL("/uibundle/ui.css"):      "text/css",
		ui.Bundle.URL("/uibundle/datastar.js"): "javascript",
		ui.Assets.URL("/uiassets/ui.js"):       "javascript",
		ui.Assets.URL("/uiassets/theme.css"):   "text/css",
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, BASE_URL+url, nil))
		body, _ := io.ReadAll(w.Body)
		if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Type"), want) || len(body) == 0 {
			t.Errorf("%s: want 200 %s with a body, got %d %q, %d bytes",
				url, want, w.Code, w.Header().Get("Content-Type"), len(body))
		}
	}
}
