package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/factorialhq/factor/auth/login"
	"github.com/factorialhq/factor/mail"
	"scaffold/internal/app"

	"github.com/jackc/pgx/v5"
)

const NEW_PASSWORD = "a brand new passphrase"

// linkCredential is the credential in the password link msg carries, the fragment after R_PASSWORD_LINK
func linkCredential(t *testing.T, msg mail.Message) string {
	t.Helper()
	_, link, ok := strings.Cut(msg.Text, BASE_URL+app.R_PASSWORD_LINK+"#")
	if !ok || !msg.Sensitive {
		t.Fatalf("want a sensitive message with a password link, got %+v", msg)
	}
	credential, _, _ := strings.Cut(link, "\n")
	return credential
}

// lastLink is the credential of the last message mailed, which must have gone to email
func lastLink(t *testing.T, mailer *mail.Fake, email string) string {
	t.Helper()
	sent := mailer.Sent()
	if len(sent) == 0 || sent[len(sent)-1].To != email {
		t.Fatalf("want a link mailed to %s, got %+v", email, sent)
	}
	return linkCredential(t, sent[len(sent)-1])
}

func usePasswordLink(b *browser, credential string, email string, password string) int {
	b.t.Helper()
	return b.do(http.MethodPost, app.R_PASSWORD_LINK, url.Values{"credential": {credential}, "email": {email}, "password": {password}}).Code
}

// cooledDown ends every user's link cooldown, as if their last request was an hour ago
func cooledDown(t *testing.T, owner *pgx.Conn) {
	t.Helper()
	if _, err := owner.Exec(context.Background(), "update magic_link_requests set requested_at = now() - interval '1 hour'"); err != nil {
		t.Fatal(err)
	}
}

func active(t *testing.T, owner *pgx.Conn, email string) bool {
	t.Helper()
	return count(t, owner, "select count(*) from users where email = $1 and active", email) == 1
}

/*
signing up mails an activation link; until it's used the account can't sign in, by password or magic link. The link's
page uses up nothing; posting it with the email and a password sets that password, activates the account and signs in,
once
*/
func TestActivationLink(t *testing.T) {
	t.Parallel()
	handler, mailer, _, owner := newPasswordApp(t)
	b := newBrowser(t, handler)
	expect(t, signUp(b, "grace@example.com", PASSWORD), http.StatusSeeOther, app.R_PASSWORD_LOGIN+"?signup=done", "")
	credential := lastLink(t, mailer, "grace@example.com")

	// inactive: neither password nor magic link signs in
	expect(t, passwordLogin(b, app.R_PASSWORD_LOGIN, "grace@example.com", PASSWORD), http.StatusSeeOther, app.R_PASSWORD_LOGIN, "")
	expect(t, b.do(http.MethodGet, app.R_PASSWORD_LOGIN, nil), http.StatusOK, "", app.R_RESEND_ACTIVATION)
	cooledDown(t, owner)
	expect(t, b.do(http.MethodPost, app.R_LOGIN, url.Values{"email": {"grace@example.com"}}), http.StatusSeeOther, app.R_LOGIN+"?link=requested", "")
	if sent := mailer.Sent(); len(sent) != 1 {
		t.Fatalf("want no sign-in link for an inactive user, got %+v", sent)
	}
	if b.cookies[login.SESSION_COOKIE] != nil {
		t.Fatal("want no session for an inactive user")
	}

	page := b.do(http.MethodGet, app.R_PASSWORD_LINK, nil)
	expect(t, page, http.StatusOK, "", `name="credential"`)
	// locked down, but the layout's own scripts load
	if csp := page.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "script-src 'self'") {
		t.Fatalf("want the link's page locked down, its own scripts allowed, got CSP %q", csp)
	}
	expect(t, b.do(http.MethodPost, app.R_PASSWORD_LINK, url.Values{"credential": {credential}, "email": {"grace@example.com"}, "password": {"short"}}),
		http.StatusUnprocessableEntity, "", credential)
	expect(t, b.do(http.MethodPost, app.R_PASSWORD_LINK, url.Values{"credential": {credential}, "email": {"mei@example.com"}, "password": {NEW_PASSWORD}}),
		http.StatusForbidden, "", "was used already")
	expect(t, b.do(http.MethodPost, app.R_PASSWORD_LINK, url.Values{"credential": {credential + "x"}, "email": {"grace@example.com"}, "password": {NEW_PASSWORD}}),
		http.StatusForbidden, "", "was used already")
	crossSite := &browser{t: t, handler: handler, cookies: map[string]*http.Cookie{}, origin: "https://elsewhere.test"}
	if code := usePasswordLink(crossSite, credential, "grace@example.com", NEW_PASSWORD); code != http.StatusForbidden {
		t.Fatalf("want a post from another site refused, got %d", code)
	}
	if active(t, owner, "grace@example.com") {
		t.Fatal("want the account inactive until the link is used")
	}

	expect(t, b.do(http.MethodPost, app.R_PASSWORD_LINK, url.Values{"credential": {credential}, "email": {" GRACE@example.com"}, "password": {NEW_PASSWORD}}),
		http.StatusSeeOther, app.R_HOME, "")
	if !active(t, owner, "grace@example.com") || b.cookies[login.SESSION_COOKIE] == nil {
		t.Fatal("want the link to activate the account and sign in")
	}
	expect(t, b.do(http.MethodGet, app.R_HOME, nil), http.StatusOK, "", "In "+app.PERSONAL_ORG_NAME)
	if n := count(t, owner, "select count(*) from password_links"); n != 0 {
		t.Fatalf("want the link used up, %d left", n)
	}

	// used: it works once
	if code := usePasswordLink(newBrowser(t, handler), credential, "grace@example.com", NEW_PASSWORD); code != http.StatusForbidden {
		t.Fatalf("want a used link refused, got %d", code)
	}
	// the password set replaced the signup's; magic links go out now too
	other := newBrowser(t, handler)
	expect(t, passwordLogin(other, app.R_PASSWORD_LOGIN, "grace@example.com", PASSWORD), http.StatusSeeOther, app.R_PASSWORD_LOGIN, "")
	expect(t, passwordLogin(other, app.R_PASSWORD_LOGIN, "grace@example.com", NEW_PASSWORD), http.StatusSeeOther, app.R_HOME, "")
	cooledDown(t, owner)
	expect(t, other.do(http.MethodPost, app.R_LOGIN, url.Values{"email": {"grace@example.com"}}), http.StatusSeeOther, app.R_LOGIN+"?link=requested", "")
	if sent := mailer.Sent(); len(sent) != 2 || sent[1].Subject != "Your sign-in link" {
		t.Fatalf("want a sign-in link once active, got %+v", sent)
	}
}

/*
an expired link sets nothing; the resend activation form mails a new one to an inactive account, and answers an unknown
email, an active account and a request inside the cooldown alike, sending nothing
*/
func TestActivationLinkExpiredAndResent(t *testing.T) {
	t.Parallel()
	handler, mailer, _, owner := newPasswordApp(t)
	b := newBrowser(t, handler)
	expect(t, signUp(b, "lin@example.com", PASSWORD), http.StatusSeeOther, app.R_PASSWORD_LOGIN+"?signup=done", "")
	expired := lastLink(t, mailer, "lin@example.com")
	if _, err := owner.Exec(context.Background(), "update password_links set expires_at = now() - interval '1 second'"); err != nil {
		t.Fatal(err)
	}
	if code := usePasswordLink(b, expired, "lin@example.com", NEW_PASSWORD); code != http.StatusForbidden {
		t.Fatalf("want an expired link refused, got %d", code)
	}
	if active(t, owner, "lin@example.com") {
		t.Fatal("want an expired link to activate nothing")
	}

	expect(t, b.do(http.MethodGet, app.R_RESEND_ACTIVATION, nil), http.StatusOK, "", "Email me a link")
	resend := func(email string) {
		t.Helper()
		expect(t, b.do(http.MethodPost, app.R_RESEND_ACTIVATION, url.Values{"email": {email}}), http.StatusSeeOther, app.R_RESEND_ACTIVATION+"?link=requested", "")
	}
	// inside the signup's cooldown
	resend("lin@example.com")
	cooledDown(t, owner)
	resend("nobody@example.com")
	resend(USER_EMAIL)
	if sent := mailer.Sent(); len(sent) != 1 {
		t.Fatalf("want nothing sent inside the cooldown, to an unknown email or an active account, got %+v", sent)
	}
	expect(t, b.do(http.MethodGet, app.R_RESEND_ACTIVATION+"?link=requested", nil), http.StatusOK, "", "within an hour")
	resend("LIN@example.com")
	if sent := mailer.Sent(); !strings.Contains(sent[len(sent)-1].Text, "within an hour") {
		t.Fatalf("want the email to say how long the link works the way the page does, got %q", sent[len(sent)-1].Text)
	}
	fresh := lastLink(t, mailer, "lin@example.com")
	if fresh == expired {
		t.Fatal("want a new link")
	}
	if code := usePasswordLink(b, expired, "lin@example.com", NEW_PASSWORD); code != http.StatusForbidden {
		t.Fatalf("want the expired link still refused, got %d", code)
	}
	if code := usePasswordLink(b, fresh, "lin@example.com", NEW_PASSWORD); code != http.StatusSeeOther || !active(t, owner, "lin@example.com") {
		t.Fatalf("want the new link to activate the account, got %d", code)
	}
}

/*
forgot password mails a link to any account, the same answer for an unknown email. Using it replaces the password,
clears failed sign-ins, and signs out every other session; a magic-link-only user gets their first password
*/
func TestForgotPassword(t *testing.T) {
	t.Parallel()
	handler, mailer, _, owner := newPasswordApp(t)
	first := newBrowser(t, handler)
	expect(t, signUp(first, "mei@example.com", PASSWORD), http.StatusSeeOther, app.R_PASSWORD_LOGIN+"?signup=done", "")
	if code := usePasswordLink(first, lastLink(t, mailer, "mei@example.com"), "mei@example.com", PASSWORD); code != http.StatusSeeOther {
		t.Fatalf("want the account activated, got %d", code)
	}
	second := newBrowser(t, handler)
	expect(t, passwordLogin(second, app.R_PASSWORD_LOGIN, "mei@example.com", PASSWORD), http.StatusSeeOther, app.R_HOME, "")
	b := newBrowser(t, handler)
	expect(t, passwordLogin(b, app.R_PASSWORD_LOGIN, "mei@example.com", "not the password"), http.StatusSeeOther, app.R_PASSWORD_LOGIN, "")
	var hash string
	if err := owner.QueryRow(context.Background(), "select password_hash from password_credentials").Scan(&hash); err != nil {
		t.Fatal(err)
	}

	expect(t, b.do(http.MethodGet, app.R_PASSWORD_LOGIN, nil), http.StatusOK, "", app.R_FORGOT_PASSWORD)
	expect(t, b.do(http.MethodGet, app.R_FORGOT_PASSWORD, nil), http.StatusOK, "", "Forgot your password?")
	cooledDown(t, owner)
	sentBefore := len(mailer.Sent())
	expect(t, b.do(http.MethodPost, app.R_FORGOT_PASSWORD, url.Values{"email": {"nobody@example.com"}}), http.StatusSeeOther, app.R_FORGOT_PASSWORD+"?link=requested", "")
	if sent := mailer.Sent(); len(sent) != sentBefore {
		t.Fatalf("want nothing mailed for an unknown email, got %+v", sent[sentBefore:])
	}
	expect(t, b.do(http.MethodPost, app.R_FORGOT_PASSWORD, url.Values{"email": {"mei@example.com"}}), http.StatusSeeOther, app.R_FORGOT_PASSWORD+"?link=requested", "")
	if sent := mailer.Sent(); sent[len(sent)-1].Subject != "Set a new password" {
		t.Fatalf("want a new password link, got %+v", sent[len(sent)-1])
	}
	expect(t, b.do(http.MethodPost, app.R_PASSWORD_LINK, url.Values{"credential": {lastLink(t, mailer, "mei@example.com")}, "email": {"mei@example.com"}, "password": {NEW_PASSWORD}}),
		http.StatusSeeOther, app.R_HOME, "")
	expect(t, b.do(http.MethodGet, app.R_HOME, nil), http.StatusOK, "", "Signed in as mei@example.com")

	var newHash string
	var failed int
	if err := owner.QueryRow(context.Background(), "select password_hash, failed_attempts from password_credentials").Scan(&newHash, &failed); err != nil {
		t.Fatal(err)
	}
	if newHash == hash || !strings.HasPrefix(newHash, "$argon2id$") || failed != 0 {
		t.Fatalf("want a new argon2id hash and no failures, got %s (%d failures)", newHash, failed)
	}
	// both other browsers are signed out
	for _, signedOut := range []*browser{first, second} {
		expect(t, signedOut.do(http.MethodGet, app.R_HOME, nil), http.StatusFound, app.R_LOGIN+"?next=%2F", "")
	}
	other := newBrowser(t, handler)
	expect(t, passwordLogin(other, app.R_PASSWORD_LOGIN, "mei@example.com", PASSWORD), http.StatusSeeOther, app.R_PASSWORD_LOGIN, "")
	expect(t, passwordLogin(other, app.R_PASSWORD_LOGIN, "mei@example.com", NEW_PASSWORD), http.StatusSeeOther, app.R_HOME, "")

	// the bootstrap user signs in by magic link; a password link gives them a password
	expect(t, b.do(http.MethodPost, app.R_FORGOT_PASSWORD, url.Values{"email": {USER_EMAIL}}), http.StatusSeeOther, app.R_FORGOT_PASSWORD+"?link=requested", "")
	if code := usePasswordLink(newBrowser(t, handler), lastLink(t, mailer, USER_EMAIL), USER_EMAIL, NEW_PASSWORD); code != http.StatusSeeOther {
		t.Fatalf("want the bootstrap user's password set, got %d", code)
	}
	expect(t, passwordLogin(newBrowser(t, handler), app.R_PASSWORD_LOGIN, USER_EMAIL, NEW_PASSWORD), http.StatusSeeOther, app.R_HOME, "")
}

/*
a user who was deactivated can't let themselves back in: no form mails them a link, and one mailed before doesn't work.
Nor can one deactivated before ever signing in
*/
func TestPasswordLinkDeactivated(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	handler, mailer, _, owner := newPasswordApp(t)
	b := newBrowser(t, handler)
	expect(t, signUp(b, "ana@example.com", PASSWORD), http.StatusSeeOther, app.R_PASSWORD_LOGIN+"?signup=done", "")
	if code := usePasswordLink(b, lastLink(t, mailer, "ana@example.com"), "ana@example.com", PASSWORD); code != http.StatusSeeOther {
		t.Fatalf("want the account activated, got %d", code)
	}
	cooledDown(t, owner)
	expect(t, b.do(http.MethodPost, app.R_FORGOT_PASSWORD, url.Values{"email": {"ana@example.com"}}), http.StatusSeeOther, app.R_FORGOT_PASSWORD+"?link=requested", "")
	before := lastLink(t, mailer, "ana@example.com")

	if _, err := owner.Exec(ctx, "update users set active = false where email = 'ana@example.com'"); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Exec(ctx, "insert into users(email, name, active) values ('invited@example.com', 'Invited', false)"); err != nil {
		t.Fatal(err)
	}
	if code := usePasswordLink(newBrowser(t, handler), before, "ana@example.com", NEW_PASSWORD); code != http.StatusForbidden {
		t.Fatalf("want a link from before the deactivation refused, got %d", code)
	}
	sent := len(mailer.Sent())
	for _, email := range []string{"ana@example.com", "invited@example.com"} {
		for _, path := range []string{app.R_FORGOT_PASSWORD, app.R_RESEND_ACTIVATION} {
			cooledDown(t, owner)
			expect(t, b.do(http.MethodPost, path, url.Values{"email": {email}}), http.StatusSeeOther, path+"?link=requested", "")
		}
		if active(t, owner, email) {
			t.Fatalf("want %s still inactive", email)
		}
	}
	if now := mailer.Sent(); len(now) != sent {
		t.Fatalf("want no link mailed to a deactivated user, got %+v", now[sent:])
	}
}

// setting a password with a link ends the sign-in links mailed before it
func TestPasswordLinkEndsMagicLinks(t *testing.T) {
	t.Parallel()
	handler, mailer, _, owner := newPasswordApp(t)
	b := newBrowser(t, handler)
	expect(t, b.do(http.MethodPost, app.R_LOGIN, url.Values{"email": {USER_EMAIL}}), http.StatusSeeOther, app.R_LOGIN+"?link=requested", "")
	if n := count(t, owner, "select count(*) from magic_links"); n != 1 {
		t.Fatalf("want a sign-in link stored, got %d", n)
	}
	cooledDown(t, owner)
	expect(t, b.do(http.MethodPost, app.R_FORGOT_PASSWORD, url.Values{"email": {USER_EMAIL}}), http.StatusSeeOther, app.R_FORGOT_PASSWORD+"?link=requested", "")
	if code := usePasswordLink(b, lastLink(t, mailer, USER_EMAIL), USER_EMAIL, NEW_PASSWORD); code != http.StatusSeeOther {
		t.Fatalf("want the password set, got %d", code)
	}
	if n := count(t, owner, "select count(*) from magic_links"); n != 0 {
		t.Fatalf("want no sign-in link left, got %d", n)
	}
}

// a sign-in that checked the old password just before a link replaced it starts no session
func TestPasswordReplacedDuringLogin(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	handler, mailer, _, owner := newPasswordApp(t)
	first := newBrowser(t, handler)
	expect(t, signUp(first, "omar@example.com", PASSWORD), http.StatusSeeOther, app.R_PASSWORD_LOGIN+"?signup=done", "")
	if code := usePasswordLink(first, lastLink(t, mailer, "omar@example.com"), "omar@example.com", PASSWORD); code != http.StatusSeeOther {
		t.Fatalf("want the account activated, got %d", code)
	}
	newHash, err := app.HashPassword(ctx, NEW_PASSWORD)
	if err != nil {
		t.Fatal(err)
	}

	// the reset, holding the user as consumePasswordLink does, commits once the sign-in has checked the old password
	reset, err := owner.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reset.Rollback(ctx) }()
	if _, err := reset.Exec(ctx, "select from users where email = 'omar@example.com' for update"); err != nil {
		t.Fatal(err)
	}
	b := newBrowser(t, handler)
	answer := make(chan *httptest.ResponseRecorder, 1)
	go func() { answer <- passwordLogin(b, app.R_PASSWORD_LOGIN, "omar@example.com", PASSWORD) }()
	waitForLock(t, reset)
	if _, err := reset.Exec(ctx, "update password_credentials set password_hash = $1", newHash); err != nil {
		t.Fatal(err)
	}
	if err := reset.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	expect(t, <-answer, http.StatusSeeOther, app.R_PASSWORD_LOGIN, "")
	if b.cookies[login.SESSION_COOKIE] != nil {
		t.Fatal("want no session for the old password")
	}
	expect(t, passwordLogin(b, app.R_PASSWORD_LOGIN, "omar@example.com", NEW_PASSWORD), http.StatusSeeOther, app.R_HOME, "")
}

// waitForLock returns once another connection to tx's database waits on a lock
func waitForLock(t *testing.T, tx pgx.Tx) {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(10 * time.Second)
	for waiting := false; !waiting; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("nothing ever waited on a lock")
		}
		if _, err := tx.Exec(ctx, "select pg_stat_clear_snapshot()"); err != nil {
			t.Fatal(err)
		}
		if err := tx.QueryRow(ctx, "select exists(select from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock')").Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
}
