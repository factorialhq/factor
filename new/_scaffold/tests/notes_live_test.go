package tests

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/factorialhq/factor/auth/login"
	"github.com/factorialhq/factor/mail"
	"scaffold/internal/app"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// liveNotesURL is where a notes list of org connects, with edit links when write
func liveNotesURL(org uuid.UUID, write bool) string {
	return app.R_NOTES_LIVE + "?" + url.Values{"org": {org.String()}, "write": {strconv.FormatBool(write)}}.Encode()
}

// newLiveApp is newOrgApp served over HTTP, whose live pages tick, and check their viewers, every few milliseconds
func newLiveApp(t *testing.T) (http.Handler, *pgxpool.Pool, *httptest.Server) {
	t.Helper()
	cfg, pool := newDatabase(t)
	cfg.LiveTickInterval = 20 * time.Millisecond
	cfg.LiveSessionsInterval = 50 * time.Millisecond
	handler := newRouter(t, cfg, pool, &mail.Fake{}, newStore(t))
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return handler, pool, server
}

// connect posts to path as b's live connection would, on server
func connect(t *testing.T, ctx context.Context, server *httptest.Server, b *browser, path string) *http.Response {
	t.Helper()
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+path, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Datastar-Request", "true")
	for _, c := range b.cookies {
		r.AddCookie(c)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// events are the SSE events of res's body, each its lines, until ctx (res's request's) ends: a test that stops
// reading doesn't leave the reader blocked
func events(ctx context.Context, res *http.Response) <-chan string {
	ch := make(chan string)
	go func() {
		defer close(ch)
		scanner := bufio.NewScanner(res.Body)
		scanner.Buffer(nil, 1<<20)
		var event strings.Builder
		for scanner.Scan() {
			if scanner.Text() != "" {
				event.WriteString(scanner.Text() + "\n")
				continue
			}
			if event.Len() > 0 {
				select {
				case ch <- event.String():
				case <-ctx.Done():
					return
				}
			}
			event.Reset()
		}
	}()
	return ch
}

// awaitFrame waits for a frame patching the notes list with want in it
func awaitFrame(t *testing.T, frames <-chan string, want string) string {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case frame, ok := <-frames:
			if !ok {
				t.Fatalf("the stream ended before a frame with %q", want)
			}
			if strings.Contains(frame, "event: datastar-patch-elements") && strings.Contains(frame, `id="`+app.NOTES_LIST_ID+`"`) && strings.Contains(frame, want) {
				return frame
			}
		case <-timeout:
			t.Fatalf("no frame with %q", want)
		}
	}
}

// a note added, edited or deleted in another tab shows in an open notes list, no reload
func TestNotesLive(t *testing.T) {
	t.Parallel()
	handler, pool, server := newLiveApp(t)
	ada := user(t, pool, USER_EMAIL)
	acme := newOrg(t, pool, "Acme", "editor", app.NotesRead, app.NotesWrite)
	acme.addMember(t, pool, ada)
	b := signIn(t, handler, pool, USER_EMAIL, acme.id)

	// the page connects to its list's topic, retrying for good
	page := b.do(http.MethodGet, app.R_NOTES, nil)
	expect(t, page, http.StatusOK, "", `@post(&#34;`+strings.ReplaceAll(liveNotesURL(acme.id, true), "&", `\u0026`)+`&#34;`)
	expect(t, page, http.StatusOK, "", "retry: &#39;always&#39;, retryMaxCount: Infinity")
	expect(t, page, http.StatusOK, "", `id="`+app.NOTES_LIST_ID+`"`)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res := connect(t, ctx, server, b, liveNotesURL(acme.id, true))
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("want a stream, got %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	frames := events(ctx, res)
	awaitFrame(t, frames, "No notes yet.")

	// another tab adds, edits and deletes a note
	expect(t, b.do(http.MethodPost, app.R_NOTE_NEW, noteValues("Plan", "step one")), http.StatusSeeOther, app.R_NOTES, "")
	id := in(t, pool, acme.scope, query[uuid.UUID]("select id from notes"))[0]
	awaitFrame(t, frames, `<a href="`+notePath(app.R_NOTE, id)+`">Plan</a>`)
	expect(t, b.do(http.MethodPost, notePath(app.R_NOTE, id), noteValues("Plan B", "step two")), http.StatusSeeOther, app.R_NOTES, "")
	awaitFrame(t, frames, ">Plan B</a>")
	expect(t, b.do(http.MethodPost, notePath(app.R_NOTE_DELETE, id), url.Values{}), http.StatusSeeOther, app.R_NOTES, "")
	awaitFrame(t, frames, "No notes yet.")
}

// a live notes list connects only to the topic its viewer's notes page shows
func TestNotesLiveRefused(t *testing.T) {
	t.Parallel()
	handler, pool, server := newLiveApp(t)
	ada, bob := user(t, pool, USER_EMAIL), user(t, pool, "bob@example.com")
	acme := newOrg(t, pool, "Acme", "reader", app.NotesRead)
	acme.addMember(t, pool, ada)
	bolt := newOrg(t, pool, "Bolt", "nobody")
	bolt.addMember(t, pool, bob)
	reader := signIn(t, handler, pool, USER_EMAIL, acme.id)
	ctx := context.Background()

	status := func(b *browser, path string) (int, string) {
		t.Helper()
		res := connect(t, ctx, server, b, path)
		defer res.Body.Close()
		return res.StatusCode, res.Header.Get("Content-Type")
	}
	for name, path := range map[string]string{
		// edit links for a reader, another org's notes, no topic
		"write": liveNotesURL(acme.id, true), "other org": liveNotesURL(bolt.id, false), "no topic": app.R_NOTES_LIVE,
	} {
		if code, _ := status(reader, path); code != http.StatusNoContent {
			t.Errorf("%s: want 204 (stop retrying), got %d", name, code)
		}
	}
	// no notes permission
	if code, _ := status(signIn(t, handler, pool, "bob@example.com", bolt.id), liveNotesURL(bolt.id, false)); code != http.StatusNoContent {
		t.Errorf("no permission: want 204, got %d", code)
	}
	// signed out: sent to sign in
	signedOut := newBrowser(t, handler)
	signedOut.cookies[login.SESSION_COOKIE] = &http.Cookie{Name: login.SESSION_COOKIE, Value: "gone"}
	if code, contentType := status(signedOut, liveNotesURL(acme.id, false)); code != http.StatusOK || contentType != "text/javascript" {
		t.Errorf("signed out: want a script sending the page to sign in, got %d %s", code, contentType)
	}
	// the reader's own topic streams
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	res := connect(t, cancelCtx, server, reader, liveNotesURL(acme.id, false))
	defer res.Body.Close()
	awaitFrame(t, events(cancelCtx, res), "needs the notes.write permission")
}

// an open notes list stops getting notes once its viewer leaves the org or their role loses notes.read, and its
// reconnect is refused. Leaving the org ends it even while another org of theirs would let them read notes.
func TestNotesLiveEndsWhenAccessLost(t *testing.T) {
	t.Parallel()
	handler, pool, server := newLiveApp(t)
	ada, bob := user(t, pool, USER_EMAIL), user(t, pool, "bob@example.com")
	acme := newOrg(t, pool, "Acme", "reader", app.NotesRead)
	acme.addMember(t, pool, ada)
	bolt := newOrg(t, pool, "Bolt", "reader", app.NotesRead)
	bolt.addMember(t, pool, bob)
	cy := user(t, pool, "cy@example.com")
	acme.addMember(t, pool, cy)
	cove := newOrg(t, pool, "Cove", "reader", app.NotesRead)
	cove.addMember(t, pool, cy)

	for name, c := range map[string]struct {
		email  string
		org    org
		revoke func(app.Session) (int64, error)
	}{
		"left the org": {USER_EMAIL, acme, exec("delete from memberships where user_id = $1", ada)},
		"role lost notes.read": {"bob@example.com", bolt, exec(
			"delete from role_permissions where role_id = $1", bolt.roleId)},
		// the session falls back to Cove, where cy may read notes, but the list open is Acme's
		"left one of two orgs": {"cy@example.com", acme, exec("delete from memberships where user_id = $1", cy)},
	} {
		b := signIn(t, handler, pool, c.email, c.org.id)
		// the stream is closed however the case ends, or the server's Close waits on it
		ctx, cancel := context.WithCancel(context.Background())
		res := connect(t, ctx, server, b, liveNotesURL(c.org.id, false))
		t.Cleanup(func() { cancel(); res.Body.Close() })
		frames := events(ctx, res)
		awaitFrame(t, frames, "No notes yet.")

		in(t, pool, c.org.scope, c.revoke)
		timeout := time.After(10 * time.Second)
	drain:
		for {
			select {
			case _, ok := <-frames:
				if !ok {
					break drain
				}
			case <-timeout:
				t.Fatalf("%s: want the stream ended", name)
			}
		}

		again := connect(t, context.Background(), server, b, liveNotesURL(c.org.id, false))
		again.Body.Close()
		if again.StatusCode != http.StatusNoContent {
			t.Errorf("%s: want the reconnect refused, 204, got %d", name, again.StatusCode)
		}
	}
}
