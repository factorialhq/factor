package login

import (
	"fmt"
	"net/http"
	"strings"
)

// Credentials reads what a request signs in with: an API key as a bearer token, or a browser's session cookie.
type Credentials struct {
	// Disabled is an app running without sign-in (local dev): it reads none, and the app signs everyone in its own way
	Disabled bool
}

// Bearer is r's "Authorization: Bearer" token, "" for none.
func (c Credentials) Bearer(r *http.Request) string {
	if c.Disabled {
		return ""
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return token
}

// SessionKey is r's session cookie (see SessionKey), "" for none.
func (c Credentials) SessionKey(r *http.Request) string {
	if c.Disabled {
		return ""
	}
	return SessionKey(r)
}

// Refusals answer a request that isn't signed in (401, or the sign-in page for a browser) or lacks a permission (403).
// read says whether a browser's request was a read or a write, for the app's error page or toast. WriteError is required.
type Refusals struct {
	// LoginPath is the sign-in page a browser that isn't signed in goes to, coming back once signed in
	LoginPath string
	// WriteError writes msg with status: JSON for api (read is false and unused), otherwise the app's error page for a
	// read or toast for a write
	WriteError func(w http.ResponseWriter, r *http.Request, api bool, read bool, status int, msg string)
	// PermissionLabel names permission for people, the way the app's role editor does. nil names it as is.
	PermissionLabel func(permission string) string
}

// ApiInvalidCredentials answers an API request whose credentials sign in nobody.
func (f Refusals) ApiInvalidCredentials(w http.ResponseWriter, r *http.Request) {
	f.WriteError(w, r, true, false, http.StatusUnauthorized, "Login failed due to invalid credentials")
}

// ApiInvalidPermissions answers an API request signed in without permission.
func (f Refusals) ApiInvalidPermissions(w http.ResponseWriter, r *http.Request, permission string) {
	f.WriteError(w, r, true, false, http.StatusForbidden, fmt.Sprintf("Missing required permission: '%s'", permission))
}

// BrowserInvalidCredentials sends a browser that isn't signed in to LoginPath.
func (f Refusals) BrowserInvalidCredentials(w http.ResponseWriter, r *http.Request) {
	RedirectToLogin(w, r, f.LoginPath)
}

// BrowserInvalidPermissions tells a signed-in browser it lacks permission, named by PermissionLabel since people read it.
func (f Refusals) BrowserInvalidPermissions(w http.ResponseWriter, r *http.Request, permission string, read bool) {
	label := permission
	if f.PermissionLabel != nil {
		label = f.PermissionLabel(permission)
	}
	msg := fmt.Sprintf("Missing required permission: %s. Ask an administrator to grant it.", label)
	f.WriteError(w, r, false, read, http.StatusForbidden, msg)
}
