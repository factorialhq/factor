package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	netmail "net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/auth/login"
	"github.com/factorialhq/factor/errs"

	"github.com/aarondl/opt/omit"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

/*
Self-signup and sign-in with a password. Signing up adds, in one transaction, an inactive user, their password
(password_credentials, an argon2id hash), a personal org, and their membership there with its owner role, which holds
every permission (createPersonalOrg, which Google's signup shares: google_login.go). Inactive users can't sign in, by
password, magic link or Google, until a password link (password_links.go), which signing up mails them, activates them
(users.active). Password sign-in starts a pkg/auth login session like a magic link does; resolveScope then works in the
user's org.
*/

const (
	R_SIGNUP         = "/signup"
	R_PASSWORD_LOGIN = "/login/password"

	// PERSONAL_ORG_NAME names the org signing up makes
	PERSONAL_ORG_NAME = "Personal"
	// OWNER_ROLE is the role of the membership signing up makes: it holds every one of PERMISSIONS
	OWNER_ROLE = "owner"

	PASSWORD_MIN_LENGTH = 12 // characters
	// PASSWORD_MAX_LENGTH bounds what a request makes argon2id hash
	PASSWORD_MAX_LENGTH = 256 // characters
	// PASSWORD_FORM_MAX bounds the sign-in and signup forms, in bytes
	PASSWORD_FORM_MAX = 8 << 10

	// PASSWORD_MAX_FAILURES wrong passwords in a row, each within PASSWORD_LOCKOUT of the last, pause an account's password
	// sign-in until PASSWORD_LOCKOUT after the last. Known gap: the count is per account only, so anyone who knows an email
	// can pause its password sign-in (magic link still works), and nothing limits one client guessing across many
	// accounts; a per-client limit belongs with exposing this beyond a trusted network, as for signup.
	PASSWORD_MAX_FAILURES = 10
	PASSWORD_LOCKOUT      = 15 * time.Minute

	// PASSWORD_PROVIDER names password sign-in in the failure log (login.Failure.Provider)
	PASSWORD_PROVIDER = "password"
)

// Why a password sign-in failed, besides pkg/auth/login's REASON_s (login.Failure.Reason)
const (
	REASON_NO_PASSWORD  = "NO_PASSWORD"
	REASON_BAD_PASSWORD = "BAD_PASSWORD"
	REASON_THROTTLED    = "THROTTLED"
)

var MESSAGE_PASSWORD_FAILED = fmt.Sprintf("Wrong email or password. After %d wrong passwords in a row, password sign-in pauses for %d minutes.",
	PASSWORD_MAX_FAILURES, int(PASSWORD_LOCKOUT.Minutes()))

const (
	MESSAGE_INACTIVE    = "This account isn't active yet, so it can't sign in. Open the activation link we emailed you."
	MESSAGE_SIGNED_UP   = "Your account is created. To activate it, open the link we emailed you: it asks for your password once more, then signs you in."
	MESSAGE_EMAIL_TAKEN = "An account with that email already exists. Sign in instead."
	MESSAGE_BUSY        = "Too many sign-ins at once, please try again in a moment."
)

// ErrEmailTaken is a signup whose email already has a user
var ErrEmailTaken = errors.New("an account with that email already exists")

// mountPasswordLogin mounts signing up, and signing in with a password
func (a *App) mountPasswordLogin(r chi.Router) {
	r.Get(R_SIGNUP, a.signupPage)
	r.Post(R_SIGNUP, a.signup)
	r.Get(R_PASSWORD_LOGIN, a.passwordLoginPage)
	r.Post(R_PASSWORD_LOGIN, a.passwordLogin)
}

// passwordSessions are the app's Sessions with failed password sign-ins going back to R_PASSWORD_LOGIN
func (a *App) passwordSessions() login.Sessions {
	sessions := a.sessions
	sessions.LoginPath = R_PASSWORD_LOGIN
	return sessions
}

func (a *App) passwordFailures() login.Failures {
	return login.Failures{Sessions: a.passwordSessions(), Provider: PASSWORD_PROVIDER, Next: login.Next}
}

// passwordForm parses r's form, from BaseUrl's origin and within PASSWORD_FORM_MAX, or answers it and returns false
func (a *App) passwordForm(w http.ResponseWriter, r *http.Request) bool {
	return a.postedForm(w, r, PASSWORD_FORM_MAX)
}

/*
postedForm parses r's form, posted from BaseUrl's origin and within max bytes, or answers it and returns false. The
Origin check is the app's CSRF defense: a browser sends it with every form post, and another site can't set it.
*/
func (a *App) postedForm(w http.ResponseWriter, r *http.Request, max int64) bool {
	w.Header().Set("Cache-Control", "no-store")
	if origin := r.Header.Get("Origin"); origin == "" || origin != strings.TrimRight(a.Cfg.BaseUrl, "/") {
		http.Error(w, "Submit the form from the app's own page.", http.StatusForbidden)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, max)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form.", http.StatusBadRequest)
		return false
	}
	return true
}

// signupProblem is what's wrong with signing up with email and password, "" for nothing
func signupProblem(email string, password string) string {
	address, err := netmail.ParseAddress(email)
	if err != nil || address.Address != email || len(email) > 320 {
		return "Enter a valid email address."
	}
	return passwordProblem(password)
}

// passwordProblem is what's wrong with password as a new one, "" for nothing
func passwordProblem(password string) string {
	if n := utf8.RuneCountInString(password); n < PASSWORD_MIN_LENGTH || n > PASSWORD_MAX_LENGTH {
		return fmt.Sprintf("Use a password of %d to %d characters.", PASSWORD_MIN_LENGTH, PASSWORD_MAX_LENGTH)
	}
	return ""
}

/*
signup adds an inactive account for the form's email and password (Signup), mails it a password link to activate it once
that commits (requestPasswordLink), then sends the browser to sign in, on to where it was headed. A link that fails to go
out is only logged: the account is there, and the resend activation form sends another. It answers a taken email with
MESSAGE_EMAIL_TAKEN, so it tells anyone whether an email has an account. Known gap: nothing throttles signing up, per
client or overall, beyond argon2Slots bounding the hashing and the link cooldown bounding mail per address; whoever
exposes this beyond a trusted network must rate limit it, or anyone can have it mail any number of addresses, using up
the mail provider's quota and the sending domain's reputation.
*/
func (a *App) signup(w http.ResponseWriter, r *http.Request) {
	if !a.passwordForm(w, r) {
		return
	}
	next := login.Next(r)
	email := strings.TrimSpace(r.PostForm.Get("email"))
	password := r.PostForm.Get("password")
	if problem := signupProblem(email, password); problem != "" {
		a.renderSignupPage(w, http.StatusUnprocessableEntity, next, email, problem)
		return
	}
	hash, err := HashPassword(r.Context(), password)
	if err == nil {
		_, err = Signup(r.Context(), a.Pool, email, hash)
	}
	if err == nil {
		if err := a.requestPasswordLink(r.Context(), email, true); err != nil {
			log.Printf("requesting a signup's activation link: %v", err)
		}
	}
	if errors.Is(err, ErrEmailTaken) {
		a.renderSignupPage(w, http.StatusConflict, next, email, MESSAGE_EMAIL_TAKEN)
		return
	}
	if errors.Is(err, ErrPasswordBusy) {
		a.writeError(w, r, false, http.StatusServiceUnavailable, MESSAGE_BUSY)
		return
	}
	if err != nil {
		log.Printf("signing up: %v", err)
		a.writeError(w, r, false, http.StatusInternalServerError, "Something went wrong, please try again")
		return
	}
	target := R_PASSWORD_LOGIN + "?signup=done"
	if next != "" {
		target += "&next=" + url.QueryEscape(next)
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

/*
Signup adds, in one transaction, an inactive user with email, their password's passwordHash (HashPassword), a personal
org, and the user's membership there with its OWNER_ROLE, which holds every one of PERMISSIONS (createPersonalOrg). It
returns the new user in their org, or ErrEmailTaken.

Signing up proves nothing about the email: anyone can sign up with someone else's address and pick its password, which
is why the user starts inactive. A password link (password_links.go) activates them, and handles that:

  - it's the app's own link, which works for an inactive user: pkg/auth's magic links are only for active ones. Don't
    set users.active to get one sent, as the password stored works from then on.
  - opening the link proves the email, not who picked the password, so it has them set a new one, replacing the stored
    hash with setting users.active.
  - the email's owner can ask for that link (resend activation, forgot password), so a squatter can't keep them out:
    their own signup gets ErrEmailTaken, and Google can't sign them in (google_login.go) until they use it. Don't have a
    second signup replace the stored password instead, or a squatter could replace the owner's just before they open
    the link.
*/
func Signup(ctx context.Context, pool *pgxpool.Pool, email string, passwordHash string) (OrgScope, error) {
	return Tx(ctx, pool, true, func(s Session) (OrgScope, error) {
		users, err := auth.Postgres{}.UsersCreate(s, []auth.UserCreate{{Email: email}})
		if emailTaken(err) {
			return OrgScope{}, ErrEmailTaken
		}
		if err != nil {
			return OrgScope{}, err
		}
		updated, err := auth.Postgres{}.UsersUpdate(s, []auth.UserUpdate{{Id: users[0].Id, Active: omit.From(false)}})
		if err != nil {
			return OrgScope{}, err
		}
		scope, err := createPersonalOrg(s, updated[0])
		if err != nil {
			return OrgScope{}, err
		}
		_, err = s.tx.Exec(s.ctx, "insert into password_credentials(user_id, password_hash) values ($1, $2)", scope.User.Id, passwordHash)
		return scope, err
	})
}

// emailTaken is whether err is a user insert refused because the email has a user already
func emailTaken(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.ConstraintName == "users_lower_email_key"
}

/*
createPersonalOrg adds, in s's transaction, a personal org (PERSONAL_ORG_NAME) and user's membership there with its
OWNER_ROLE, which holds every one of PERMISSIONS, and returns user in it. From then on s's transaction works in the new
org (app.org_id), as the policies only let a transaction write its own org's rows; s's OrgId doesn't follow.
*/
func createPersonalOrg(s Session, user auth.User) (OrgScope, error) {
	orgId, err := uuid.NewV7()
	if err != nil {
		return OrgScope{}, err
	}
	if _, err := s.tx.Exec(s.ctx, "select set_config('app.org_id', $1, true)", orgId.String()); err != nil {
		return OrgScope{}, err
	}
	if _, err := s.tx.Exec(s.ctx, "insert into orgs(id, name) values ($1, $2)", orgId, PERSONAL_ORG_NAME); err != nil {
		return OrgScope{}, err
	}
	if err := EnsurePermissions(s); err != nil {
		return OrgScope{}, err
	}
	roles, err := auth.PostgresAccess{}.RolesCreate(s, []auth.RoleCreate{{
		Name: OWNER_ROLE, Description: omit.From("Owns the org: holds every permission"),
	}})
	if err != nil {
		return OrgScope{}, err
	}
	names := make([]string, len(PERMISSIONS))
	for i, permission := range PERMISSIONS {
		names[i] = string(permission)
	}
	if _, err := (auth.PostgresAccess{}).RolesLinkPermissions(s, []uuid.UUID{roles[0].Id}, names, true); err != nil {
		return OrgScope{}, err
	}
	if _, err := s.tx.Exec(s.ctx, "insert into memberships(user_id, role_id) values ($1, $2)", user.Id, roles[0].Id); err != nil {
		return OrgScope{}, err
	}
	return OrgScope{User: user, OrgId: orgId}, nil
}

// errPasswordReplaced is a sign-in whose password was replaced while it was being checked
var errPasswordReplaced = errors.New("password replaced during the sign-in")

// passwordCredential is a user's password sign-in: found false when the email has no user, or one without a password
type passwordCredential struct {
	found  bool
	user   auth.User
	hash   string
	paused bool
}

/*
claimPasswordAttempt is email's user and password, with this sign-in counted as a failure before its password is
checked: the count and the check against PASSWORD_MAX_FAILURES are one statement, which Postgres runs one at a time per
row, so parallel guesses can't outrun the lockout. A right password clears the count after (clearPasswordFailures).
paused is an account at PASSWORD_MAX_FAILURES within PASSWORD_LOCKOUT, whose attempt isn't counted. Users and
password_credentials are global, so s needs no org.
*/
func claimPasswordAttempt(s Session, email string) (passwordCredential, error) {
	user, err := auth.Postgres{}.UserByEmail(s, email)
	if errors.Is(err, auth.ErrUserNotFound) {
		return passwordCredential{}, nil
	}
	if err != nil {
		return passwordCredential{}, err
	}
	c := passwordCredential{found: true, user: user}
	// a failure past PASSWORD_LOCKOUT since the last starts the count over
	err = s.tx.QueryRow(s.ctx, `update password_credentials set
			failed_attempts = case when last_failed_at > now() - make_interval(secs => $3) then failed_attempts + 1 else 1 end,
			last_failed_at = now()
		where user_id = $1
			and not coalesce(failed_attempts >= $2 and last_failed_at > now() - make_interval(secs => $3), false)
		returning password_hash`,
		user.Id, PASSWORD_MAX_FAILURES, PASSWORD_LOCKOUT.Seconds()).Scan(&c.hash)
	if !errors.Is(err, pgx.ErrNoRows) {
		return c, err
	}
	// no password, or paused
	err = s.tx.QueryRow(s.ctx, "select exists(select from password_credentials where user_id = $1)", user.Id).Scan(&c.paused)
	c.found = c.paused
	return c, err
}

// clearPasswordFailures starts userId's count of wrong passwords over, after a right one
func clearPasswordFailures(s Session, userId uuid.UUID) error {
	_, err := s.tx.Exec(s.ctx, "update password_credentials set failed_attempts = 0, last_failed_at = null where user_id = $1", userId)
	return err
}

// uncountPasswordAttempt takes back the failure claimPasswordAttempt counted for an attempt whose password was never checked
func uncountPasswordAttempt(s Session, userId uuid.UUID) error {
	_, err := s.tx.Exec(s.ctx, "update password_credentials set failed_attempts = greatest(failed_attempts - 1, 0) where user_id = $1", userId)
	return err
}

/*
releasePasswordAttempt runs fix (uncountPasswordAttempt or clearPasswordFailures) for an attempt that ended in an error,
not a wrong password, so the error doesn't count toward PASSWORD_MAX_FAILURES. Best effort: it only logs its own error.
*/
func (a *App) releasePasswordAttempt(ctx context.Context, userId uuid.UUID, fix func(Session, uuid.UUID) error) {
	_, err := Tx(context.WithoutCancel(ctx), a.Pool, true, func(s Session) (struct{}, error) {
		return struct{}{}, fix(s, userId)
	})
	if err != nil {
		log.Printf("%s login: releasing an attempt's failure count: %v", PASSWORD_PROVIDER, err)
	}
}

/*
passwordLogin signs the browser in with the form's email and password, then sends it on to where it was headed. A wrong
password, an unknown email, an email without a password and an account paused after PASSWORD_MAX_FAILURES wrong
passwords all get the same answer, and each hashes the password once (against a dummy when there's no hash to check), so
their timing is close, though not the same: they write different rows first. An inactive account is told so, but only
with its right password. The hash is checked outside any transaction: argon2id takes a while, and holding a connection
meanwhile would let a burst of sign-ins drain the pool. When argon2Slots stay full for ARGON2_WAIT, it answers 503, for
every one of those cases alike. An attempt that ends in an error, its password unchecked or right, isn't left counted
as a wrong password.
*/
func (a *App) passwordLogin(w http.ResponseWriter, r *http.Request) {
	if !a.passwordForm(w, r) {
		return
	}
	email := strings.TrimSpace(r.PostForm.Get("email"))
	password := r.PostForm.Get("password")
	failures := a.passwordFailures()
	internal := func(err error) {
		log.Printf("%s login failed for %q (%s): %q", PASSWORD_PROVIDER, email, login.REASON_INTERNAL, err)
		a.writeError(w, r, false, http.StatusInternalServerError, "Something went wrong, please try again")
	}
	if utf8.RuneCountInString(password) > PASSWORD_MAX_LENGTH {
		failures.Fail(w, r, email, REASON_BAD_PASSWORD, errors.New("password too long"), login.ERROR_FAILED)
		return
	}
	c, err := Tx(r.Context(), a.Pool, true, func(s Session) (passwordCredential, error) {
		return claimPasswordAttempt(s, email)
	})
	if err != nil {
		internal(err)
		return
	}
	if !c.found {
		// as long as a wrong password takes
		if _, err := VerifyPassword(r.Context(), password, dummyHash()); errors.Is(err, ErrPasswordBusy) {
			a.writeError(w, r, false, http.StatusServiceUnavailable, MESSAGE_BUSY)
			return
		}
		reason := login.REASON_NO_USER
		if c.user.Id != uuid.Nil {
			reason = REASON_NO_PASSWORD
		}
		failures.Fail(w, r, email, reason, errors.New("no password for that email"), login.ERROR_FAILED)
		return
	}
	if c.paused {
		if _, err := VerifyPassword(r.Context(), password, dummyHash()); errors.Is(err, ErrPasswordBusy) {
			a.writeError(w, r, false, http.StatusServiceUnavailable, MESSAGE_BUSY)
			return
		}
		failures.Fail(w, r, email, REASON_THROTTLED, errors.New("too many wrong passwords"), login.ERROR_FAILED)
		return
	}
	ok, err := VerifyPassword(r.Context(), password, c.hash)
	if err != nil {
		a.releasePasswordAttempt(r.Context(), c.user.Id, uncountPasswordAttempt)
	}
	if errors.Is(err, ErrPasswordBusy) {
		a.writeError(w, r, false, http.StatusServiceUnavailable, MESSAGE_BUSY)
		return
	}
	if err != nil {
		internal(err)
		return
	}
	if !ok {
		// claimPasswordAttempt counted it already
		failures.Fail(w, r, email, REASON_BAD_PASSWORD, errors.New("wrong password"), login.ERROR_FAILED)
		return
	}
	if !c.user.Active {
		a.releasePasswordAttempt(r.Context(), c.user.Id, clearPasswordFailures)
		failures.Refused(w, r, email, login.REASON_INACTIVE, auth.ErrUserInactive)
		return
	}
	key, err := login.NewKey()
	if err == nil {
		_, err = Tx(r.Context(), a.Pool, true, func(s Session) (struct{}, error) {
			if err := a.sessions.Replace(s, r, key, email); err != nil {
				return struct{}{}, err
			}
			// Replace locked the user, so a password link replacing the password (consumePasswordLink) is either done,
			// and seen here, or waits and then ends this session
			var current bool
			err := s.tx.QueryRow(s.ctx, "select exists(select from password_credentials where user_id = $1 and password_hash = $2)",
				c.user.Id, c.hash).Scan(&current)
			if err != nil {
				return struct{}{}, err
			}
			if !current {
				return struct{}{}, errPasswordReplaced
			}
			return struct{}{}, clearPasswordFailures(s, c.user.Id)
		})
	}
	if err != nil && !errors.Is(err, errPasswordReplaced) {
		// the password was right, but the rollback kept it counted
		a.releasePasswordAttempt(r.Context(), c.user.Id, clearPasswordFailures)
	}
	switch {
	case errors.Is(err, errPasswordReplaced):
		failures.Fail(w, r, email, REASON_BAD_PASSWORD, err, login.ERROR_FAILED)
	case errors.Is(err, auth.ErrUserInactive):
		failures.Refused(w, r, email, login.REASON_INACTIVE, err)
	case errors.Is(err, auth.ErrNoUserWithEmail):
		failures.Fail(w, r, email, login.REASON_NO_USER, err, login.ERROR_FAILED)
	case err != nil:
		internal(err)
	default:
		a.sessions.SetSessionCookie(w, key)
		next := login.Next(r)
		if next == "" {
			next = R_HOME
		}
		http.Redirect(w, r, next, http.StatusSeeOther)
	}
}

// redirectSignedIn sends a browser that's already signed in on to where it was headed, and says whether it did
func (a *App) redirectSignedIn(w http.ResponseWriter, r *http.Request) bool {
	signedIn, err := a.sessions.SignedIn(r)
	errs.Check(err)
	if !signedIn {
		return false
	}
	next := login.Next(r)
	if next == "" {
		next = R_HOME
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
	return true
}

// passwordLoginPage asks for an email and password, saying why the last try failed, or that signing up worked
func (a *App) passwordLoginPage(w http.ResponseWriter, r *http.Request) {
	if a.redirectSignedIn(w, r) {
		return
	}
	var message Node
	// only password sign-in's: the sign-in page's error cookie (Google's) reaches this path too
	if failed, ok := a.passwordSessions().TakeError(w, r); ok && failed.Provider == PASSWORD_PROVIDER {
		switch failed.Kind {
		case login.ERROR_FAILED:
			message = P(Role("alert"), Text(MESSAGE_PASSWORD_FAILED))
		case login.ERROR_REFUSED:
			message = P(Role("alert"), Text(MESSAGE_INACTIVE+" "), A(Href(R_RESEND_ACTIVATION), Text("Send a new activation link")))
		}
	} else if r.URL.Query().Get("signup") == "done" {
		message = P(Text(MESSAGE_SIGNED_UP))
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	errs.Check(page("Sign in",
		H1(Text("Sign in")),
		message,
		FormEl(Method("post"), Action(login.URL(R_PASSWORD_LOGIN, login.Next(r))),
			Label(For("email"), Text("Email")),
			Input(ID("email"), Name("email"), Type("email"), AutoComplete("email"), Required()),
			Label(For("password"), Text("Password")),
			Input(ID("password"), Name("password"), Type("password"), AutoComplete("current-password"), Required()),
			Button(Type("submit"), Text("Sign in"))),
		a.googleButton(login.Next(r), "Sign in with Google"),
		P(A(Href(login.URL(R_LOGIN, login.Next(r))), Text("Email me a sign-in link instead")),
			Text(" · "), A(Href(R_FORGOT_PASSWORD), Text("Forgot your password?")),
			Text(" · "), A(Href(login.URL(R_SIGNUP, login.Next(r))), Text("Create an account"))),
	).Render(w))
}

func (a *App) signupPage(w http.ResponseWriter, r *http.Request) {
	if a.redirectSignedIn(w, r) {
		return
	}
	a.renderSignupPage(w, http.StatusOK, login.Next(r), "", "")
}

/*
renderSignupPage asks for an email and password to sign up with, email filled in and problem said when not "", going on
to sign in, and then to next
*/
func (a *App) renderSignupPage(w http.ResponseWriter, status int, next string, email string, problem string) {
	var message Node
	if problem != "" {
		message = P(Role("alert"), Text(problem))
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	errs.Check(page("Create an account",
		H1(Text("Create an account")),
		message,
		FormEl(Method("post"), Action(login.URL(R_SIGNUP, next)),
			Label(For("email"), Text("Email")),
			Input(ID("email"), Name("email"), Type("email"), AutoComplete("email"), Value(email), Required()),
			Label(For("password"), Text("Password")),
			Input(ID("password"), Name("password"), Type("password"), AutoComplete("new-password"), Required(),
				// no maxlength: browsers cut a longer paste to it silently, storing a password the user doesn't have
				MinLength(strconv.Itoa(PASSWORD_MIN_LENGTH))),
			Button(Type("submit"), Text("Create account"))),
		a.googleButton(next, "Sign up with Google"),
		P(Text("Already have an account? "), A(Href(login.URL(R_PASSWORD_LOGIN, next)), Text("Sign in")),
			Text(" · "), A(Href(R_RESEND_ACTIVATION), Text("Send a new activation link"))),
	).Render(w))
}
