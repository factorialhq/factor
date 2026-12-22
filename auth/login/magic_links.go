package login

import (
	"context"
	"crypto/rand"
	"errors"
	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/errs"
	"github.com/factorialhq/factor/mail"
	"github.com/factorialhq/factor/pgtx"
	"io"
	"net/http"
	netmail "net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	// MAGIC_LINK_PATH is the page a magic link opens
	MAGIC_LINK_PATH = "/login/link"
	// MAGIC_LINK_LIFETIME is how long a link signs in after it was sent
	MAGIC_LINK_LIFETIME = 15 * time.Minute
	// MAGIC_LINK_COOLDOWN is how soon after a link went to someone a request sends them another
	MAGIC_LINK_COOLDOWN = time.Minute
	// MAGIC_LINK_FORM_MAX bounds a request's or a sign-in's form body
	MAGIC_LINK_FORM_MAX = 4096
	// magicLinkPageCSP lets the page's inline script read the link's fragment and post its form, and the page load the
	// app's own stylesheets and scripts, nothing else
	magicLinkPageCSP = "default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self'; form-action 'self'; " +
		"frame-ancestors 'none'; base-uri 'none'"
)

// ErrMagicLinkBaseURL is a Send without an https BaseURL to put in the link
var ErrMagicLinkBaseURL = errors.New("magic links need an https BaseURL")

/*
MagicLinks signs browsers in with one-time links sent by email (MagicLinkSender mails them). A link is
<BaseURL>MAGIC_LINK_PATH#<id>.<token>: the fragment stays out of access logs, and opening it signs in nobody (mail
scanners open links). Its page (Page) posts the credential with the email it was sent to (Consume), which starts a login
session through Sessions. Request is the sign-in page's form asking for one: it never says whether the email has an
account.

The app keeps what's its own as fields: the page template (Page) and how a requested link gets sent (Queue), both
required, and which emails it blocks (Sessions.Blocked; nil blocks none).
*/
type MagicLinks struct {
	Sessions Sessions
	// BaseURL is the app's https origin: requests and sign-ins must come from it (Origin)
	BaseURL string
	// Queue sends user, who asked for a link, one, in the request's transaction: queueing a job that calls
	// MagicLinkSender.Send (and stores what it returns) after commit, so a slow provider never holds the request. Request
	// only calls it for an active user outside MAGIC_LINK_COOLDOWN, under a lock on them.
	Queue func(ctx context.Context, tx pgx.Tx, user auth.User) error
	// Page writes the page MAGIC_LINK_PATH opens: a form whose script reads the fragment into a "credential" field and
	// posts it with "email". Headers are set already.
	Page func(w io.Writer) error
}

// MagicLinkSender mails sign-in links to <BaseURL>MAGIC_LINK_PATH, where the app mounts MagicLinks' page and Consume.
// All fields are required.
type MagicLinkSender struct {
	// BaseURL is the app's https origin, which links point at
	BaseURL string
	Mailer  mail.Mailer
	// Email is the message carrying link to to, which signs in for lifetime. Send sets its To, Sensitive and
	// IdempotencyKey.
	Email func(to string, link string, lifetime time.Duration) mail.Message
}

// MagicLinkSent is a link that went out. It signs in only once Link is stored with auth.Store.MagicLinkIssue.
type MagicLinkSent struct {
	ProviderId string
	Link       auth.MagicLinkIssue
}

func (m MagicLinks) sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	return origin != "" && origin == strings.TrimRight(m.BaseURL, "/")
}

/*
Send mails a fresh link signing in user at email. Nothing is stored: the caller stores the returned Link after a
confirmed send, so a link whose send failed never signs in. Each call is a new link with an idempotency key of its own,
so a retry mails a fresh one. A failed send is a *mail.SendError keeping only the delivery status, as provider errors
can echo the message, which holds the credential.
*/
func (m MagicLinkSender) Send(ctx context.Context, userId uuid.UUID, email string) (MagicLinkSent, error) {
	base, err := url.Parse(m.BaseURL)
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil {
		return MagicLinkSent{}, ErrMagicLinkBaseURL
	}
	id, err := uuid.NewV7()
	if err != nil {
		return MagicLinkSent{}, err
	}
	token := rand.Text()
	link := base.ResolveReference(&url.URL{Path: MAGIC_LINK_PATH, Fragment: id.String() + "." + token}).String()
	msg := m.Email(email, link, MAGIC_LINK_LIFETIME)
	msg.To, msg.Sensitive, msg.IdempotencyKey = email, true, "magic-link-"+id.String()
	if msg.Tag == "" {
		msg.Tag = "magic_link"
	}
	providerId, err := m.Mailer.Send(ctx, msg)
	if err != nil {
		send_err := mail.AsSendError(err)
		return MagicLinkSent{}, &mail.SendError{Status: send_err.Status, Permanent: send_err.Permanent, Msg: "Sign-in email delivery failed."}
	}
	return MagicLinkSent{ProviderId: providerId, Link: auth.MagicLinkIssue{
		Id: id, UserId: userId, Email: email, Token: token, Lifetime: MAGIC_LINK_LIFETIME,
	}}, nil
}

// form parses r's form, from BaseURL's origin and within MAGIC_LINK_FORM_MAX, or answers it and returns false
func (m MagicLinks) form(w http.ResponseWriter, r *http.Request, wrongOrigin string) bool {
	w.Header().Set("Cache-Control", "no-store")
	if !m.sameOrigin(r) {
		http.Error(w, wrongOrigin, http.StatusForbidden)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, MAGIC_LINK_FORM_MAX)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid sign-in form.", http.StatusBadRequest)
		return false
	}
	return true
}

// Request asks for a link to the form's email, then goes back to the sign-in page with ?link=requested whether or not
// one will go: an unknown, inactive or blocked email, or one inside the cooldown, looks the same. Mount on POST.
func (m MagicLinks) Request(w http.ResponseWriter, r *http.Request) {
	if !m.form(w, r, "Submit the form from the sign-in page.") {
		return
	}
	email := strings.TrimSpace(r.PostForm.Get("email"))
	address, err := netmail.ParseAddress(email)
	blocked := m.Sessions.Blocked != nil && m.Sessions.Blocked(email)
	if err == nil && address.Address == email && len(email) <= 320 && !blocked {
		_, err = pgtx.Run(r.Context(), m.Sessions.Pool, true, func(tx pgx.Tx) (struct{}, error) {
			user, ok, err := m.Sessions.Store.MagicLinkRequest(txSession{r.Context(), tx}, email, MAGIC_LINK_COOLDOWN)
			if err != nil || !ok {
				return struct{}{}, err
			}
			return struct{}{}, m.Queue(r.Context(), tx, user)
		})
		if errs.Check(err) {
			http.Error(w, "Couldn't request a sign-in link. Try again.", http.StatusServiceUnavailable)
			return
		}
	}
	http.Redirect(w, r, m.Sessions.LoginPath+"?link=requested", http.StatusSeeOther)
}

// PageHandler writes the page a link opens (Page), uncached and allowed only its own script. Mount on GET of MAGIC_LINK_PATH.
func (m MagicLinks) PageHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", magicLinkPageCSP)
	errs.Check(m.Page(w))
}

// Consume signs in with the page's credential and email: uses up the link and starts a login session in one
// transaction, then goes to /. Mount on POST of MAGIC_LINK_PATH.
func (m MagicLinks) Consume(w http.ResponseWriter, r *http.Request) {
	if !m.form(w, r, "Open the sign-in link from your email.") {
		return
	}
	idText, token, _ := strings.Cut(r.PostForm.Get("credential"), ".")
	id, err := uuid.Parse(idText)
	email := strings.TrimSpace(r.PostForm.Get("email"))
	const invalid = "This link cannot sign you in. Check the email address or request a new link from the sign-in page."
	if err != nil || token == "" || (m.Sessions.Blocked != nil && m.Sessions.Blocked(email)) {
		http.Error(w, invalid, http.StatusForbidden)
		return
	}
	key, err := NewKey()
	if err == nil {
		_, err = pgtx.Run(r.Context(), m.Sessions.Pool, true, func(tx pgx.Tx) (struct{}, error) {
			session := txSession{r.Context(), tx}
			if _, err := m.Sessions.Store.MagicLinkConsume(session, id, token, email); err != nil {
				return struct{}{}, err
			}
			return struct{}{}, m.Sessions.Replace(session, r, key, email)
		})
	}
	if errors.Is(err, auth.ErrMagicLinkInvalid) || errors.Is(err, auth.ErrNoUserWithEmail) || errors.Is(err, auth.ErrUserInactive) || errors.Is(err, ErrEmailBlocked) {
		http.Error(w, invalid, http.StatusForbidden)
		return
	}
	if errs.Check(err) {
		http.Error(w, "Sign-in failed. Reopen your sign-in link and try again.", http.StatusInternalServerError)
		return
	}
	m.Sessions.SetSessionCookie(w, key)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
