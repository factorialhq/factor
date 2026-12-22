package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/auth/login"
	"github.com/factorialhq/factor/errs"
	"github.com/factorialhq/factor/mail"
	"github.com/factorialhq/factor/pgtx"

	"github.com/aarondl/opt/omit"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

/*
Password links verify an email and set its user's password, by one-time links mailed to it: signing up sends one, and
the resend activation and forgot password forms send another. Opening one asks for a new password: setting it replaces
the stored hash (which, after signing up, may be a squatter's: see Signup), clears failed sign-ins, activates the user
(users.active), ends every login session and sign-in link they had, and signs this browser in. pkg/auth's magic links only sign in active
users, so these are the app's own (password_links), built the same way: <BaseUrl>R_PASSWORD_LINK#<id>.<token>, the
fragment kept out of logs and opening the page doing nothing, so mail scanners don't use links up, and only the token's
SHA-256 digest stored, once the email went out.

Links are only for active users and those who signed up and never signed in (passwordLinkAllowed), so one whose access was
revoked by setting users.active to false can't let themselves back in.
*/

const (
	// R_PASSWORD_LINK is the page a password link opens, where posting a new password uses it up
	R_PASSWORD_LINK = "/login/password/link"
	// R_FORGOT_PASSWORD mails any user a password link, active or not
	R_FORGOT_PASSWORD = "/login/password/forgot"
	// R_RESEND_ACTIVATION mails an inactive user a password link
	R_RESEND_ACTIVATION = "/signup/resend"

	// PASSWORD_LINK_LIFETIME is how long a password link works after it was sent
	PASSWORD_LINK_LIFETIME = time.Hour

	// passwordLinkPageCSP lets the page's inline script read the link's fragment and post its form, and the layout
	// (ui.Page) load its own stylesheets and scripts, nothing else
	passwordLinkPageCSP = "default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self'; form-action 'self'; " +
		"frame-ancestors 'none'; base-uri 'none'"
)

const MESSAGE_LINK_INVALID = "This link can't set a password: it expired, was used already, or went to another email."

/*
MESSAGE_LINK_REQUESTED answers every request for a link alike, so it doesn't say whether the email has an account.
Sign-in and password links share a cooldown (claimLinkRequest), so asking again sooner sends nothing.
*/
var MESSAGE_LINK_REQUESTED = "If that email has an account a link can go to, it's on its way. It works once, within " +
	durationText(PASSWORD_LINK_LIFETIME) + ". No email? Ask again after " + durationText(login.MAGIC_LINK_COOLDOWN) + "."

// durationText is d in words for messages, e.g. "an hour" or "10 minutes", rounded to the minute, or to the hour from two
func durationText(d time.Duration) string {
	if d >= 2*time.Hour {
		d = d.Round(time.Hour)
	}
	switch {
	case d == time.Hour:
		return "an hour"
	case d > time.Hour && d%time.Hour == 0:
		return strconv.Itoa(int(d/time.Hour)) + " hours"
	case d.Round(time.Minute) <= time.Minute:
		return "a minute"
	default:
		return strconv.Itoa(int(d.Round(time.Minute)/time.Minute)) + " minutes"
	}
}

/*
passwordLinkAllowed is the condition on users u for a password link to go to u, and to work: u is active, or signed up
with a password and hasn't activated yet. Activating signs in, so an inactive user who ever signed in, or who has no
password, was deactivated instead. To turn away a signup that never activated, delete the user: deactivating changes
nothing, as they're inactive already.
*/
const passwordLinkAllowed = `(u.active or u.last_login_at is null
	and exists(select from password_credentials c where c.user_id = u.id))`

// errPasswordLinkInvalid is a password link that can't set a password: unknown, wrong token or email, expired, used, or
// its user was deactivated
var errPasswordLinkInvalid = errors.New("password link can't set a password")

// mountPasswordLinks mounts asking for a password link, and the page one opens
func (a *App) mountPasswordLinks(r chi.Router, limits login.Limits) {
	r.Get(R_FORGOT_PASSWORD, a.forgotPasswordPage)
	r.With(limits.LinkRequest).Post(R_FORGOT_PASSWORD, a.passwordLinkRequest(R_FORGOT_PASSWORD, false))
	r.Get(R_RESEND_ACTIVATION, a.resendActivationPage)
	r.With(limits.LinkRequest).Post(R_RESEND_ACTIVATION, a.passwordLinkRequest(R_RESEND_ACTIVATION, true))
	r.Get(R_PASSWORD_LINK, a.passwordLinkPage)
	r.With(limits.OpenLink).Post(R_PASSWORD_LINK, a.setPasswordWithLink)
}

/*
claimLinkRequest claims userId's magic_link_requests row for a link by email, which sign-in and password links share,
and says whether it did: not when another claim was within login.MAGIC_LINK_COOLDOWN. Links are stored only once their
email went out, after commit, too late for parallel requests to see; their upserts of this row wait on each other
instead.
*/
func claimLinkRequest(ctx context.Context, tx pgx.Tx, userId uuid.UUID) (bool, error) {
	var claimed bool
	err := tx.QueryRow(ctx, `insert into magic_link_requests(user_id) values ($1)
		on conflict (user_id) do update set requested_at = now()
		where magic_link_requests.requested_at <= now() - make_interval(secs => $2)
		returning true`, userId, login.MAGIC_LINK_COOLDOWN.Seconds()).Scan(&claimed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return claimed, err
}

/*
requestPasswordLink mails email's user a password link once this transaction commits, when there's one (an inactive
one only, for inactiveOnly) who may have it (passwordLinkAllowed) outside the cooldown (claimLinkRequest), and does
nothing otherwise. Known gap: the request
waits for the send, as for magic links, while an unknown email returns at once, so how long it takes tells whether the
email has an account. Sending from a job queue (pkg/jobqueue) would close that and keep the provider off the request.
*/
func (a *App) requestPasswordLink(ctx context.Context, email string, inactiveOnly bool) error {
	_, err := Tx(ctx, a.Pool, true, func(s Session) (struct{}, error) {
		user, err := auth.Postgres{}.UserByEmail(s, email)
		if errors.Is(err, auth.ErrUserNotFound) || err == nil && inactiveOnly && user.Active {
			return struct{}{}, nil
		}
		if err != nil {
			return struct{}{}, err
		}
		committer, ok := s.tx.(pgtx.AfterCommitter)
		if !ok {
			return struct{}{}, errors.New("password link requested outside a pgtx transaction")
		}
		var allowed bool
		err = s.tx.QueryRow(s.ctx, "select "+passwordLinkAllowed+" from users u where u.id = $1", user.Id).Scan(&allowed)
		if err != nil || !allowed {
			return struct{}{}, err
		}
		claimed, err := claimLinkRequest(s.ctx, s.tx, user.Id)
		if err != nil || !claimed {
			return struct{}{}, err
		}
		committer.AfterCommit(func() { a.sendPasswordLink(context.WithoutCancel(ctx), user) })
		return struct{}{}, nil
	})
	return err
}

// passwordLinkDigest is what's stored of a token: SHA-256, hex. Tokens are random and long, so no salt or stretching.
func passwordLinkDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

/*
sendPasswordLink mails user a fresh password link, then stores it: a link whose send failed never works. Links go only
to an https BaseUrl, or an http one in local dev. Failures are logged, without a provider's message, which can echo the
link: only one without a status, which comes from the transport or the mailer itself.
*/
func (a *App) sendPasswordLink(ctx context.Context, user auth.User) {
	base, err := url.Parse(a.Cfg.BaseUrl)
	if err != nil || base.Host == "" || base.Scheme != "https" && !(a.Cfg.LocalDev && base.Scheme == "http") {
		log.Printf("not sending user %s a password link: SCAFFOLD_BASE_URL isn't https", user.Id)
		return
	}
	id, err := uuid.NewV7()
	if err != nil {
		log.Printf("sending user %s a password link: %v", user.Id, err)
		return
	}
	token := rand.Text()
	link := base.ResolveReference(&url.URL{Path: R_PASSWORD_LINK, Fragment: id.String() + "." + token}).String()
	msg := passwordLinkEmail(user.Active, link)
	msg.To, msg.Sensitive, msg.IdempotencyKey, msg.Tag = user.Email, true, "password-link-"+id.String(), "password_link"
	if _, err := a.Mailer.Send(ctx, msg); err != nil {
		send_err := mail.AsSendError(err)
		if send_err.Status == 0 {
			log.Printf("sending user %s a password link failed (permanent: %t): %s", user.Id, send_err.Permanent, send_err.Msg)
		} else {
			log.Printf("sending user %s a password link failed with status %d (permanent: %t)", user.Id, send_err.Status,
				send_err.Permanent)
		}
		return
	}
	_, err = Tx(ctx, a.Pool, true, func(s Session) (struct{}, error) {
		_, err := s.tx.Exec(s.ctx, `insert into password_links(id, user_id, email, digest, expires_at)
			values ($1, $2, $3, $4, now() + make_interval(secs => $5))`,
			id, user.Id, user.Email, passwordLinkDigest(token), PASSWORD_LINK_LIFETIME.Seconds())
		return struct{}{}, err
	})
	if err != nil {
		log.Printf("storing the password link sent to user %s: %v", user.Id, err)
	}
}

// passwordLinkEmail is the message carrying link: activating the account for an inactive user, a new password otherwise
func passwordLinkEmail(active bool, link string) mail.Message {
	works := "It works once, within " + durationText(PASSWORD_LINK_LIFETIME) + ":\n\n" + link + "\n"
	if !active {
		return mail.Message{
			Subject: "Activate your account",
			Text:    "Open this link to confirm your email, set your password and activate your account. " + works,
		}
	}
	return mail.Message{
		Subject: "Set a new password",
		Text: "Open this link to set a new password; doing so signs out your other devices. " + works +
			"\nYour API keys keep working. If someone else may have been in your account, revoke the ones you don't recognize on " +
			"the API keys page.\n" +
			"\nIf you didn't ask for it, ignore this email: your password stays as it is.\n",
	}
}

/*
consumePasswordLink uses up the link id with token, sent to email, and sets its user's password to passwordHash: it
deletes the user's other links too, sign-in ones included, clears their failed sign-ins, ends every login session they
have and activates them. Their API keys stay, as programs depend on them: the email and the page say to review them. It
returns the user, or errPasswordLinkInvalid. It locks the user before their password, as passwordLogin does, so a
sign-in with the old password either finds it replaced or has its session ended here.
*/
func consumePasswordLink(s Session, id uuid.UUID, token string, email string, passwordHash string) (auth.User, error) {
	var userId uuid.UUID
	// a concurrent consume waits on the row, then finds it gone. The user must still have the email the link went to.
	err := s.tx.QueryRow(s.ctx, `delete from password_links l using users u
		where l.id = $1 and l.digest = $2 and l.expires_at > now() and lower(l.email) = lower($3)
			and u.id = l.user_id and lower(u.email) = lower(l.email)
		returning l.user_id`, id, passwordLinkDigest(token), strings.TrimSpace(email)).Scan(&userId)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.User{}, errPasswordLinkInvalid
	}
	if err != nil {
		return auth.User{}, err
	}
	if _, err := s.tx.Exec(s.ctx, "delete from password_links where user_id = $1", userId); err != nil {
		return auth.User{}, err
	}
	if _, err := s.tx.Exec(s.ctx, "delete from magic_links where user_id = $1", userId); err != nil {
		return auth.User{}, err
	}
	// the link may have gone out before they were deactivated
	var allowed bool
	err = s.tx.QueryRow(s.ctx, "select true from users u where u.id = $1 and "+passwordLinkAllowed+" for update of u", userId).Scan(&allowed)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.User{}, errPasswordLinkInvalid
	}
	if err != nil {
		return auth.User{}, err
	}
	_, err = s.tx.Exec(s.ctx, `insert into password_credentials(user_id, password_hash) values ($1, $2)
		on conflict (user_id) do update set password_hash = excluded.password_hash, failed_attempts = 0, last_failed_at = null`,
		userId, passwordHash)
	if err != nil {
		return auth.User{}, err
	}
	// whoever signed in with the old password, or a squatter's, is signed out
	if err := (auth.Postgres{}).LoginSessionsDeleteForUsers(s, []uuid.UUID{userId}); err != nil {
		return auth.User{}, err
	}
	users, err := auth.Postgres{}.UsersUpdate(s, []auth.UserUpdate{{Id: userId, Active: omit.From(true)}})
	if err != nil {
		return auth.User{}, err
	}
	return users[0], nil
}

/*
passwordLinkRequest answers the forgot password form (inactiveOnly false) or the resend activation one (true): it mails
the form's email a password link (requestPasswordLink), then goes back to path with ?link=requested, whether or not one
went. Known gap: it answers sooner when none went (see requestPasswordLink), so its timing can tell whether the email has
an account.
*/
func (a *App) passwordLinkRequest(path string, inactiveOnly bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.passwordForm(w, r) {
			return
		}
		if err := a.requestPasswordLink(r.Context(), strings.TrimSpace(r.PostForm.Get("email")), inactiveOnly); err != nil {
			log.Printf("requesting a password link: %v", err)
			a.writeError(w, r, false, http.StatusServiceUnavailable, "Couldn't request a link. Try again.")
			return
		}
		http.Redirect(w, r, path+"?link=requested", http.StatusSeeOther)
	}
}

func (a *App) forgotPasswordPage(w http.ResponseWriter, r *http.Request) {
	a.renderLinkRequestPage(w, r, "Forgot your password?", R_FORGOT_PASSWORD,
		"Enter your account's email, and we'll send a link to set a new password.")
}

func (a *App) resendActivationPage(w http.ResponseWriter, r *http.Request) {
	a.renderLinkRequestPage(w, r, "Activate your account", R_RESEND_ACTIVATION,
		"Enter the email you signed up with, and we'll send a new link to activate your account.")
}

// renderLinkRequestPage asks for an email to send a password link to, posting to path
func (a *App) renderLinkRequestPage(w http.ResponseWriter, r *http.Request, title string, path string, intro string) {
	var message Node
	if r.URL.Query().Get("link") == "requested" {
		message = P(Role("status"), Text(MESSAGE_LINK_REQUESTED))
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	errs.Check(page(title,
		H1(Text(title)),
		P(Text(intro)),
		message,
		FormEl(Method("post"), Action(path),
			Label(For("email"), Text("Email")),
			Input(ID("email"), Name("email"), Type("email"), AutoComplete("email"), Required()),
			Button(Type("submit"), Text("Email me a link"))),
		P(A(Href(R_PASSWORD_LOGIN), Text("Sign in"))),
	).Render(w))
}

func (a *App) passwordLinkPage(w http.ResponseWriter, r *http.Request) {
	a.renderPasswordLinkPage(w, http.StatusOK, "", "", "")
}

/*
renderPasswordLinkPage is the page a password link opens: its script puts the link's fragment in the form, which posts
it with the email the link went to and a new password. Opening it uses up nothing, so mail scanners following links
don't. After a password it refused, credential and email come back filled in, with problem said.
*/
func (a *App) renderPasswordLinkPage(w http.ResponseWriter, status int, credential string, email string, problem string) {
	var message Node
	if problem != "" {
		message = P(Role("alert"), Text(problem))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", passwordLinkPageCSP)
	w.WriteHeader(status)
	errs.Check(page("Set your password",
		H1(Text("Set your password")),
		P(Text("Choose a password: the one you signed up with, or a new one. Setting it signs out your other devices. "+
			"API keys keep working: if someone else may have been in your account, revoke the ones you don't recognize on the API keys page.")),
		message,
		FormEl(Method("post"), Action(R_PASSWORD_LINK),
			Label(For("email"), Text("Email the link went to")),
			Input(ID("email"), Name("email"), Type("email"), AutoComplete("username"), Value(email), Required()),
			Label(For("password"), Text("Password")),
			Input(ID("password"), Name("password"), Type("password"), AutoComplete("new-password"), Required(),
				// no maxlength: browsers cut a longer paste to it silently, storing a password the user doesn't have
				MinLength(strconv.Itoa(PASSWORD_MIN_LENGTH))),
			Input(Type("hidden"), Name("credential"), Value(credential)),
			Button(Type("submit"), Disabled(), Text("Set password and sign in"))),
		P(ID("message")),
		Script(Raw(`const form = document.forms[0];
if (location.hash) form.elements.credential.value = location.hash.slice(1);
history.replaceState(null, "", location.pathname);
if (form.elements.credential.value) {
	form.querySelector("button").disabled = false;
} else {
	document.getElementById("message").textContent = "Open the link from your email.";
}`)),
	).Render(w))
}

/*
setPasswordWithLink sets the form's password with the link in its credential (consumePasswordLink), then signs the
browser in and sends it home. The password is hashed before the transaction, as argon2id takes a while.
*/
func (a *App) setPasswordWithLink(w http.ResponseWriter, r *http.Request) {
	if !a.passwordForm(w, r) {
		return
	}
	w.Header().Set("Referrer-Policy", "same-origin")
	credential := r.PostForm.Get("credential")
	email := strings.TrimSpace(r.PostForm.Get("email"))
	password := r.PostForm.Get("password")
	invalid := func() {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		errs.Check(page("Link can't be used",
			P(Role("alert"), Text(MESSAGE_LINK_INVALID)),
			P(A(Href(R_FORGOT_PASSWORD), Text("Email me a new link"))),
		).Render(w))
	}
	idText, token, _ := strings.Cut(credential, ".")
	id, err := uuid.Parse(idText)
	if err != nil || token == "" {
		invalid()
		return
	}
	if problem := passwordProblem(password); problem != "" {
		a.renderPasswordLinkPage(w, http.StatusUnprocessableEntity, credential, email, problem)
		return
	}
	// a bogus or used-up credential gets no argon2id hash: consumePasswordLink checks it again, with the email
	live, err := Tx(r.Context(), a.Pool, false, func(s Session) (bool, error) {
		var live bool
		err := s.tx.QueryRow(s.ctx, `select exists(select from password_links
			where id = $1 and digest = $2 and expires_at > now())`, id, passwordLinkDigest(token)).Scan(&live)
		return live, err
	})
	if err == nil && !live {
		invalid()
		return
	}
	var hash string
	if err == nil {
		hash, err = HashPassword(r.Context(), password)
	}
	if errors.Is(err, ErrPasswordBusy) {
		a.writeError(w, r, false, http.StatusServiceUnavailable, MESSAGE_BUSY)
		return
	}
	var key string
	if err == nil {
		key, err = login.NewKey()
	}
	if err == nil {
		_, err = Tx(r.Context(), a.Pool, true, func(s Session) (struct{}, error) {
			user, err := consumePasswordLink(s, id, token, email, hash)
			if err != nil {
				return struct{}{}, err
			}
			return struct{}{}, a.sessions.Replace(s, r, key, user.Email)
		})
	}
	if errors.Is(err, errPasswordLinkInvalid) {
		invalid()
		return
	}
	if err != nil {
		log.Printf("setting a password with a link: %v", err)
		a.writeError(w, r, false, http.StatusInternalServerError, "Something went wrong, please reopen the link and try again")
		return
	}
	a.sessions.SetSessionCookie(w, key)
	http.Redirect(w, r, R_HOME, http.StatusSeeOther)
}
