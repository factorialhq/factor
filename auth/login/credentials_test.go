package login

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCredentialsReadBearerAndSessionCookie(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization", "Bearer key")
	r.AddCookie(&http.Cookie{Name: SESSION_COOKIE, Value: "session"})
	if got := (Credentials{}).Bearer(r); got != "key" {
		t.Fatalf("expected the bearer token, got %q", got)
	}
	if got := (Credentials{}).SessionKey(r); got != "session" {
		t.Fatalf("expected the session cookie, got %q", got)
	}
	disabled := Credentials{Disabled: true}
	if disabled.Bearer(r) != "" || disabled.SessionKey(r) != "" {
		t.Fatal("expected no credentials with sign-in disabled")
	}

	other := httptest.NewRequest(http.MethodGet, "/", nil)
	other.Header.Set("Authorization", "Basic key")
	if got := (Credentials{}).Bearer(other); got != "" {
		t.Fatalf("expected no token from a non-bearer header, got %q", got)
	}
	if got := (Credentials{}).SessionKey(other); got != "" {
		t.Fatalf("expected no session key without the cookie, got %q", got)
	}
}

type refusal struct {
	api, read bool
	status    int
	msg       string
}

func recordRefusals(got *refusal) Refusals {
	return Refusals{
		LoginPath: "/login",
		WriteError: func(w http.ResponseWriter, r *http.Request, api bool, read bool, status int, msg string) {
			*got = refusal{api, read, status, msg}
		},
		PermissionLabel: func(permission string) string { return strings.ToUpper(permission) },
	}
}

func TestRefusals(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodGet, "/things", nil)
	var got refusal
	f := recordRefusals(&got)

	f.ApiInvalidCredentials(httptest.NewRecorder(), r)
	if want := (refusal{true, false, http.StatusUnauthorized, "Login failed due to invalid credentials"}); got != want {
		t.Fatalf("expected %+v, got %+v", want, got)
	}
	f.ApiInvalidPermissions(httptest.NewRecorder(), r, "things")
	if want := (refusal{true, false, http.StatusForbidden, "Missing required permission: 'things'"}); got != want {
		t.Fatalf("expected %+v, got %+v", want, got)
	}
	f.BrowserInvalidPermissions(httptest.NewRecorder(), r, "things", true)
	if want := (refusal{false, true, http.StatusForbidden, "Missing required permission: THINGS. Ask an administrator to grant it."}); got != want {
		t.Fatalf("expected %+v, got %+v", want, got)
	}
	f.PermissionLabel = nil
	f.BrowserInvalidPermissions(httptest.NewRecorder(), r, "things", false)
	if !strings.Contains(got.msg, ": things.") {
		t.Fatalf("expected the permission as is without a label, got %q", got.msg)
	}

	w := httptest.NewRecorder()
	f.BrowserInvalidCredentials(w, r)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/login?next=%2Fthings" {
		t.Fatalf("expected a redirect to sign in and back, got %d to %q", w.Code, w.Header().Get("Location"))
	}
}
