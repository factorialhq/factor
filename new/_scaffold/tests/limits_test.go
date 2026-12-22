package tests

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	"github.com/factorialhq/factor/auth/login"
	"scaffold/internal/app"
	"scaffold/internal/config"
)

// one client's wrong passwords stop it at that email, not the account's owner elsewhere, whose sign-in isn't paused
func TestSignInLimitLeavesOwnerIn(t *testing.T) {
	t.Parallel()
	handler, _, pool, _ := newPasswordApp(t)
	owner := newBrowser(t, handler)
	owner.remoteAddr = "203.0.113.7:50000"
	signUp(owner, "lin@example.com", PASSWORD)
	in(t, pool, app.OrgScope{}, exec("update users set active = true where email = 'lin@example.com'"))

	attacker := newBrowser(t, handler)
	attacker.remoteAddr = "198.51.100.1:50000"
	most := login.DefaultSignInRates.ClientEmail[0].Max
	for range most {
		expect(t, passwordLogin(attacker, app.R_PASSWORD_LOGIN, "lin@example.com", "not the password"), http.StatusSeeOther, app.R_PASSWORD_LOGIN, "")
	}
	refused := passwordLogin(attacker, app.R_PASSWORD_LOGIN, "LIN@example.com", PASSWORD)
	expect(t, refused, http.StatusTooManyRequests, "", "Too many attempts. Try again in")
	if refused.Header().Get("Retry-After") == "" {
		t.Fatal("want Retry-After")
	}
	expect(t, passwordLogin(owner, app.R_PASSWORD_LOGIN, "lin@example.com", PASSWORD), http.StatusSeeOther, app.R_HOME, "")

	// across accounts, each tried once
	for i := range login.DefaultSignInRates.Client[0].Max - most {
		w := passwordLogin(attacker, app.R_PASSWORD_LOGIN, fmt.Sprintf("user%d@example.com", i), "not the password")
		expect(t, w, http.StatusSeeOther, app.R_PASSWORD_LOGIN, "")
	}
	expect(t, passwordLogin(attacker, app.R_PASSWORD_LOGIN, "another@example.com", "not the password"), http.StatusTooManyRequests, "", "")
	// an emailed link is the way back in after too many wrong passwords, so its forms still answer
	for _, path := range []string{login.MAGIC_LINK_PATH, app.R_PASSWORD_LINK} {
		expect(t, attacker.do(http.MethodPost, path, url.Values{"email": {"lin@example.com"}}), http.StatusForbidden, "", "")
	}
}

// PASSWORD_MAX_FAILURES pauses sign-in for everyone, so it takes more than one client gets to fail in a day
func TestLockoutNeedsManyClients(t *testing.T) {
	t.Parallel()
	for _, rate := range login.DefaultSignInRates.ClientEmail {
		if rate.Per >= app.PASSWORD_LOCKOUT && 2*rate.Max < app.PASSWORD_MAX_FAILURES {
			continue
		}
		t.Errorf("%+v lets one client pause an account", rate)
	}
}

// every form that mails a link shares a count, per client whatever the email, and so does signing up on its own
func TestMailLimits(t *testing.T) {
	t.Parallel()
	handler, mailer, _, _ := newPasswordApp(t)
	b := newBrowser(t, handler)
	paths := []string{app.R_LOGIN, app.R_FORGOT_PASSWORD, app.R_RESEND_ACTIVATION}
	for i := range login.DefaultLinkRates.Client[0].Max {
		w := b.do(http.MethodPost, paths[i%len(paths)], url.Values{"email": {fmt.Sprintf("user%d@example.com", i)}})
		if w.Code != http.StatusSeeOther {
			t.Fatalf("want request %d answered, got %d", i, w.Code)
		}
	}
	for _, path := range paths {
		expect(t, b.do(http.MethodPost, path, url.Values{"email": {USER_EMAIL}}), http.StatusTooManyRequests, "", "Too many attempts")
	}
	if sent := mailer.Sent(); len(sent) != 0 {
		t.Fatalf("want no mail, got %d", len(sent))
	}

	for i := range login.DefaultSignUpRates.Client[0].Max {
		// a password too short, so nothing is hashed: a refused form counts too
		expect(t, signUp(b, fmt.Sprintf("user%d@example.com", i), "short"), http.StatusUnprocessableEntity, "", "")
	}
	expect(t, signUp(b, "last@example.com", PASSWORD), http.StatusTooManyRequests, "", "Too many attempts")
}

// behind a trusted proxy the client is the one it names, whatever the client sent; from elsewhere the header means nothing
func TestLimitClientBehindProxy(t *testing.T) {
	t.Parallel()
	handler, _ := newApp(t, func(cfg *config.Config) { cfg.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")} })
	most := login.DefaultSignInRates.ClientEmail[0].Max
	try := func(remoteAddr string, forwarded string) int {
		form := url.Values{"email": {"nobody@example.com"}, "password": {"not the password"}}
		r := httptest.NewRequest(http.MethodPost, BASE_URL+app.R_PASSWORD_LOGIN, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", BASE_URL)
		r.Header.Set("X-Forwarded-For", forwarded)
		r.RemoteAddr = remoteAddr
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	for name, c := range map[string]struct{ remoteAddr, client string }{
		"behind the proxy": {"10.0.0.2:50000", ", 198.51.100.1"},
		"direct":           {"198.51.100.2:50000", ""},
	} {
		for i := range most {
			if code := try(c.remoteAddr, fmt.Sprintf("192.0.2.%d", i)+c.client); code != http.StatusSeeOther {
				t.Fatalf("%s: want try %d answered, got %d", name, i, code)
			}
		}
		if code := try(c.remoteAddr, "192.0.2.200"+c.client); code != http.StatusTooManyRequests {
			t.Fatalf("%s: want a made up address not to start over, got %d", name, code)
		}
	}
	if code := try("10.0.0.2:50000", "198.51.100.3"); code != http.StatusSeeOther {
		t.Fatalf("want another client behind the proxy let in, got %d", code)
	}
}
