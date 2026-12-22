package app

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/auth/login"
	"github.com/factorialhq/factor/errs"
	"github.com/factorialhq/factor/mail"
	"github.com/factorialhq/factor/pgtx"
	"github.com/factorialhq/factor/ratelimit"
	"github.com/factorialhq/factor/web"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// mountLogin mounts sign-in by magic link: the sign-in page asks for one by email, the link's page signs in with it.
// Then signing up and password sign-in (password_login.go), password links (password_links.go), and Google's when
// configured (google_login.go).
func (a *App) mountLogin(r chi.Router) {
	links := login.MagicLinks{
		Sessions: a.sessions,
		BaseURL:  a.Cfg.BaseUrl,
		Queue:    a.queueMagicLink,
		Page:     magicLinkPage().Render,
	}
	limits := a.loginLimits()
	r.Get(R_LOGIN, a.loginPage)
	r.With(limits.LinkRequest).Post(R_LOGIN, links.Request)
	r.Get(login.MAGIC_LINK_PATH, links.PageHandler)
	r.With(limits.OpenLink).Post(login.MAGIC_LINK_PATH, links.Consume)
	// POST only: a cross-site link or prefetch must not end the session (SameSite=Lax sends the cookie on top-level GETs)
	r.Post(R_LOGOUT, a.sessions.Logout)
	if a.devLoginMounted() {
		r.Post(R_DEV_LOGIN, a.devLogin)
	}
	a.mountPasswordLogin(r, limits)
	a.mountPasswordLinks(r, limits)
	a.mountGoogleLogin(r, limits)
}

// loginLimits holds signing up, asking for links and signing in to pkg/auth's default rates per client and per email. One
// for the router, as it keeps the counts.
func (a *App) loginLimits() login.Limits {
	return login.Limits{
		Limiter: ratelimit.New(),
		Clients: ratelimit.Clients{Proxies: a.Cfg.TrustedProxies},
		BaseURL: a.Cfg.BaseUrl,
		Refuse: func(w http.ResponseWriter, r *http.Request, wait time.Duration) {
			a.writeError(w, r, false, http.StatusTooManyRequests, "Too many attempts. Try again in "+durationText(wait)+".")
		},
	}
}

/*
devLoginMounted is whether R_DEV_LOGIN is: local dev with a bootstrap user, where links can't go out (they need an
https BaseUrl and a mail key), on a localhost BaseUrl. A box that's reachable from elsewhere has another BaseUrl, so
LOCAL_DEV left on there doesn't sign anyone in as the bootstrap user.
*/
func (a *App) devLoginMounted() bool {
	base, err := url.Parse(a.Cfg.BaseUrl)
	return a.Cfg.LocalDev && a.Cfg.BootstrapUserEmail != "" && err == nil && loopback(base.Hostname())
}

// loopback is whether host names this machine
func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

/*
devLogin signs the browser in as the bootstrap user, no email. It needs a post whose Origin is BaseUrl, so another site
can't sign a browser in, from a loopback address, with BaseUrl's Host and no X-Forwarded-For, Forwarded or X-Real-IP.
That refuses clients on other machines, and ones a proxy here (nginx, ngrok, cloudflared) passes on when it adds those
headers or keeps its own Host. A plain TCP tunnel (ssh -R) passes on whatever its client sends, so don't open one to
this port with LOCAL_DEV on.
*/
func (a *App) devLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	base, baseErr := url.Parse(a.Cfg.BaseUrl)
	proxied := r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Forwarded") != "" || r.Header.Get("X-Real-IP") != ""
	if err != nil || !loopback(host) || baseErr != nil || !strings.EqualFold(r.Host, base.Host) || proxied {
		http.Error(w, "Local dev sign-in only works from this machine, not through a proxy.", http.StatusForbidden)
		return
	}
	if r.Header.Get("Origin") != a.Cfg.BaseUrl {
		http.Error(w, "Submit the form from the sign-in page.", http.StatusForbidden)
		return
	}
	key, err := login.NewKey()
	if err == nil {
		err = a.sessions.Start(r.Context(), r, key, a.Cfg.BootstrapUserEmail)
	}
	if errs.Check(err) {
		http.Error(w, "Sign-in failed: is SCAFFOLD_BOOTSTRAP_USER_EMAIL an active user?", http.StatusInternalServerError)
		return
	}
	a.sessions.SetSessionCookie(w, key)
	http.Redirect(w, r, R_HOME, http.StatusSeeOther)
}

/*
queueMagicLink sends user a link once the request's transaction commits, then stores it in a transaction of its own:
a link whose send failed never signs in. The request waits for the send; a job queue (pkg/jobqueue) keeps a slow
provider off it.

The stored link comes too late for MAGIC_LINK_COOLDOWN to see it from parallel requests, so the request first claims
user's magic_link_requests row in its own transaction (claimLinkRequest, shared with password links): a request inside
the cooldown of another's claim sends nothing.
*/
func (a *App) queueMagicLink(ctx context.Context, tx pgx.Tx, user auth.User) error {
	committer, ok := tx.(pgtx.AfterCommitter)
	if !ok {
		return errors.New("magic link requested outside a pgtx transaction")
	}
	claimed, err := claimLinkRequest(ctx, tx, user.Id)
	if err != nil || !claimed {
		return err
	}
	sender := login.MagicLinkSender{BaseURL: a.Cfg.BaseUrl, Mailer: a.Mailer, Email: magicLinkEmail}
	committer.AfterCommit(func() {
		ctx := context.WithoutCancel(ctx)
		sent, err := sender.Send(ctx, user.Id, user.Email)
		if err != nil {
			log.Printf("sending a sign-in link to user %s: %v", user.Id, err)
			return
		}
		_, err = Tx(ctx, a.Pool, true, func(s Session) (struct{}, error) {
			return struct{}{}, a.sessions.Store.MagicLinkIssue(s, sent.Link)
		})
		if err != nil {
			log.Printf("storing the sign-in link sent to user %s: %v", user.Id, err)
		}
	})
	return nil
}

func magicLinkEmail(to string, link string, lifetime time.Duration) mail.Message {
	return mail.Message{
		Subject: "Your sign-in link",
		Text:    "Open this link to sign in. It works once, within " + lifetime.String() + ":\n\n" + link + "\n",
	}
}

// loginPage asks for an email to send a sign-in link to, or offers Google's, saying why a Google sign-in failed. A
// browser already signed in goes on to where it was headed.
func (a *App) loginPage(w http.ResponseWriter, r *http.Request) {
	if a.redirectSignedIn(w, r) {
		return
	}
	var message, devLogin Node
	if r.URL.Query().Get("link") == "requested" {
		message = P(Text("If that email has an account, a sign-in link is on its way. Open it in this browser. " +
			"No email? Ask again after " + durationText(login.MAGIC_LINK_COOLDOWN) + "."))
	}
	if failed, ok := a.sessions.TakeError(w, r); ok {
		if text := failed.Message(a.loginProviders(), func(_ string, email string) string { return googleRefused(email) }); text != "" {
			message = P(Role("alert"), Text(text))
			if failed.Kind == login.ERROR_REFUSED && failed.Email != "" {
				message = P(Role("alert"), Text(text+" "), A(Href(R_RESEND_ACTIVATION), Text("Send a new activation link")))
			}
		}
	}
	if a.devLoginMounted() {
		devLogin = FormEl(Method("post"), Action(R_DEV_LOGIN),
			Button(Type("submit"), Text("Sign in as "+a.Cfg.BootstrapUserEmail+" (local dev)")))
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	errs.Check(page("Sign in",
		H1(Text("Sign in")),
		FormEl(Method("post"), Action(R_LOGIN),
			Label(For("email"), Text("Email")),
			Input(ID("email"), Name("email"), Type("email"), AutoComplete("email"), Required()),
			Button(Type("submit"), Text("Email me a sign-in link"))),
		message,
		a.googleButton(login.Next(r), "Sign in with Google"),
		P(A(Href(login.URL(R_PASSWORD_LOGIN, login.Next(r))), Text("Sign in with a password")),
			Text(" · "), A(Href(login.URL(R_SIGNUP, login.Next(r))), Text("Create an account"))),
		devLogin,
	).Render(w))
}

// magicLinkPage is the page a link opens: its script puts the link's fragment in the form, which posts it with the
// email the link went to. Opening it signs in nobody, so mail scanners following links don't use them up.
func magicLinkPage() Node {
	return page("Sign in",
		H1(Text("Sign in")),
		FormEl(Method("post"),
			Label(For("email"), Text("Email the link went to")),
			Input(ID("email"), Name("email"), Type("email"), AutoComplete("email"), Required()),
			Input(Type("hidden"), Name("credential")),
			Button(Type("submit"), Disabled(), Text("Sign in"))),
		P(ID("message")),
		Script(Raw(`const form = document.forms[0];
form.elements.credential.value = location.hash.slice(1);
history.replaceState(null, "", location.pathname);
if (form.elements.credential.value) {
	form.querySelector("button").disabled = false;
} else {
	document.getElementById("message").textContent = "Open the sign-in link from your email.";
}`)))
}

// home is the signed-in user's page: who and which org
func home(req web.RequestContext[Session]) web.ReadHandlerOutput {
	org := P(Text("You aren't in an org yet."))
	if req.Session.OrgId != uuid.Nil {
		var name string
		// the session's org is the only one it sees
		errs.AssertErrInternal(req.Session.tx.QueryRow(req.Ctx, "select name from orgs").Scan(&name), "reading the org")
		org = P(Text("In "+name+" "), A(Href(R_NOTES), Text("Notes")))
	}
	return renderRead(signedInPage("Home", R_HOME,
		H1(Text("Home")),
		P(Text("Signed in as "+req.Session.User.Email)),
		org,
	))
}
