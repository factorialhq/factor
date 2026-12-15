package login

import (
	"context"
	"errors"
	"github.com/factorialhq/factor/mail"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func linkEmail(to string, link string, lifetime time.Duration) mail.Message {
	return mail.Message{Subject: "Sign in", Text: link}
}

// a send mails a fresh link with its own key, marked sensitive, and returns what to store; nothing on a failure
func TestMagicLinkSend(t *testing.T) {
	t.Parallel()
	mailer := &mail.Fake{}
	m := MagicLinkSender{BaseURL: "https://app.example", Mailer: mailer, Email: linkEmail}
	userId := uuid.New()
	sent, err := m.Send(context.Background(), userId, "a@example.com")
	if err != nil {
		t.Fatal(err)
	}
	msg := mailer.Sent()[0]
	link, err := url.Parse(msg.Text)
	if err != nil || link.Host != "app.example" || link.Path != MAGIC_LINK_PATH || link.RawQuery != "" {
		t.Fatalf("want a link to the page, got %q %v", msg.Text, err)
	}
	if link.Fragment != sent.Link.Id.String()+"."+sent.Link.Token || sent.Link.UserId != userId || sent.Link.Email != "a@example.com" || sent.Link.Lifetime != MAGIC_LINK_LIFETIME {
		t.Fatalf("want the link's credential in its fragment, got %q for %+v", link.Fragment, sent.Link)
	}
	if !msg.Sensitive || msg.To != "a@example.com" || msg.IdempotencyKey != "magic-link-"+sent.Link.Id.String() || msg.Tag != "magic_link" || sent.ProviderId == "" {
		t.Fatalf("want a sensitive message keyed by the link, got %+v", msg)
	}
	again := must(m.Send(context.Background(), userId, "a@example.com"))(t)
	if again.Link.Id == sent.Link.Id || again.Link.Token == sent.Link.Token {
		t.Fatal("want each send a fresh link")
	}

	mailer.Fail = func(msg mail.Message) error {
		return &mail.SendError{Status: 422, Permanent: true, Msg: "bad message: " + msg.Text}
	}
	_, err = m.Send(context.Background(), userId, "a@example.com")
	var send_err *mail.SendError
	if !errors.As(err, &send_err) || !send_err.Permanent || send_err.Status != 422 || strings.Contains(send_err.Msg, "https://") {
		t.Fatalf("want the delivery status without the message, got %v", err)
	}
	for _, base := range []string{"http://app.example", "", "https://user@app.example"} {
		if _, err := (MagicLinkSender{BaseURL: base, Mailer: mailer, Email: linkEmail}).Send(context.Background(), userId, "a@example.com"); !errors.Is(err, ErrMagicLinkBaseURL) {
			t.Fatalf("%q: want ErrMagicLinkBaseURL, got %v", base, err)
		}
	}
}

func must[T any](v T, err error) func(t *testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// requests and sign-ins must come from the app's origin, with a small form; a bad credential never reaches the store
func TestMagicLinkForms(t *testing.T) {
	t.Parallel()
	m := MagicLinks{Sessions: Sessions{LoginPath: "/login", Blocked: func(email string) bool { return strings.HasSuffix(email, "@blocked.com") }},
		BaseURL: "https://app.example/"}
	post := func(handler http.HandlerFunc, origin string, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("want no-store, got %q", w.Header().Get("Cache-Control"))
		}
		return w
	}
	big := "email=" + strings.Repeat("a", MAGIC_LINK_FORM_MAX)
	for _, handler := range []http.HandlerFunc{m.Request, m.Consume} {
		for _, origin := range []string{"", "https://other.example", "https://app.example.evil"} {
			if code := post(handler, origin, "email=a@example.com").Code; code != http.StatusForbidden {
				t.Fatalf("origin %q: want 403, got %d", origin, code)
			}
		}
		if code := post(handler, "https://app.example", big).Code; code != http.StatusBadRequest {
			t.Fatalf("want an oversized form refused, got %d", code)
		}
	}
	// emails no link could go to look like any other: no store call, the same redirect
	for _, email := range []string{"not an email", "Name <a@example.com>", "a@blocked.com"} {
		w := post(m.Request, "https://app.example", url.Values{"email": {email}}.Encode())
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login?link=requested" {
			t.Fatalf("%q: want the requested redirect, got %d %q", email, w.Code, w.Header().Get("Location"))
		}
	}
	for _, credential := range []string{"", "not-a-uuid.token", uuid.NewString(), uuid.NewString() + "."} {
		form := url.Values{"email": {"a@example.com"}, "credential": {credential}}.Encode()
		if code := post(m.Consume, "https://app.example", form).Code; code != http.StatusForbidden {
			t.Fatalf("credential %q: want 403, got %d", credential, code)
		}
	}
	form := url.Values{"email": {"a@blocked.com"}, "credential": {uuid.NewString() + ".token"}}.Encode()
	if code := post(m.Consume, "https://app.example", form).Code; code != http.StatusForbidden {
		t.Fatalf("blocked email: want 403, got %d", code)
	}
}

// the page is the app's, uncached and allowed only its own inline script
func TestMagicLinkPage(t *testing.T) {
	t.Parallel()
	m := MagicLinks{Page: func(w io.Writer) error {
		_, err := io.WriteString(w, "<form></form>")
		return err
	}}
	w := httptest.NewRecorder()
	m.PageHandler(w, httptest.NewRequest(http.MethodGet, MAGIC_LINK_PATH, nil))
	if w.Code != http.StatusOK || w.Body.String() != "<form></form>" || w.Header().Get("Cache-Control") != "no-store" ||
		!strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") || len(w.Result().Cookies()) != 0 {
		t.Fatalf("got %d %q %v", w.Code, w.Body.String(), w.Header())
	}
}
