package login

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/factorialhq/factor/web"
	"net/http"
	"net/url"
	"time"
)

// POST_LOGIN_REDIRECT_COOKIE carries where an OIDC sign-in was headed through the trip to the provider.
const POST_LOGIN_REDIRECT_COOKIE = "post_login_redirect"

// POST_LOGIN_REDIRECT_TTL is how long a sign-in remembers where it was headed.
const POST_LOGIN_REDIRECT_TTL = 10 * time.Minute

// Next is where r's "next" says to go once signed in, when it's a path on this app's own origin, otherwise "".
func Next(r *http.Request) string {
	return web.LocalRedirect(r.URL.Query().Get("next"))
}

// URL is the sign-in path (the sign-in page, a provider's login) that goes on to next once signed in.
func URL(path string, next string) string {
	if next == "" {
		return path
	}
	return path + "?next=" + url.QueryEscape(next)
}

// setPostLoginTarget remembers target ("" clears it) until the provider sends the browser back.
func (s Sessions) setPostLoginTarget(w http.ResponseWriter, target string) {
	c := s.cookie(POST_LOGIN_REDIRECT_COOKIE, "", "/")
	c.MaxAge = -1
	if target != "" {
		c.Value = base64.RawURLEncoding.EncodeToString([]byte(target))
		c.Expires = time.Now().Add(POST_LOGIN_REDIRECT_TTL)
		c.MaxAge = 0
	}
	http.SetCookie(w, c)
}

// PostLoginTarget is where the sign-in said to go once signed in, "" for nowhere in particular.
func PostLoginTarget(r *http.Request) string {
	cookie, err := r.Cookie(POST_LOGIN_REDIRECT_COOKIE)
	if err != nil {
		return ""
	}
	decoded, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		return ""
	}
	return web.LocalRedirect(string(decoded))
}

// RedirectToLogin sends a browser that isn't signed in to the sign-in page at loginPath, coming back to the page it
// asked for once signed in.
func RedirectToLogin(w http.ResponseWriter, r *http.Request, loginPath string) {
	if r.Header.Get("Datastar-Request") != "" {
		// fetch follows a 302 and Datastar would patch the login page into this one, keeping the old URL.
		// Datastar runs a script response and never retries it, so navigate the whole page instead,
		// back to where the user was once they log in.
		w.Header().Set("Content-Type", "text/javascript")
		w.WriteHeader(http.StatusOK)
		// JSON, not strconv.Quote: Go escapes aren't all valid JS
		login, _ := json.Marshal(loginPath)
		fmt.Fprintf(w, "window.location.href = %s + '?next=' + encodeURIComponent(location.pathname + location.search)", login)
		return
	}
	target := ""
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		target = r.URL.RequestURI()
	}
	http.Redirect(w, r, URL(loginPath, target), http.StatusFound)
}
