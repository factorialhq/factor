package tests

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/factorialhq/factor/auth"
	"scaffold/internal/api"
	"scaffold/internal/app"
	"scaffold/internal/codegen/goapicli"
	"scaffold/internal/codegen/goapiclient"
	"scaffold/internal/codegen/routes"
	"scaffold/internal/model"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// apiKey is a new API key of user's in o, who must be a member there
func apiKey(t *testing.T, pool *pgxpool.Pool, o org, user uuid.UUID) string {
	t.Helper()
	return in(t, pool, app.OrgScope{User: auth.User{Id: user}, OrgId: o.id}, func(s app.Session) (string, error) {
		return app.NewApiKey(s, "test")
	})
}

// newApiServer serves the app on a fresh database over HTTP, for the generated client and CLI
func newApiServer(t *testing.T) (*httptest.Server, *pgxpool.Pool) {
	t.Helper()
	handler, pool := newOrgApp(t)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server, pool
}

func client(server *httptest.Server, key string) *goapiclient.Client {
	return &goapiclient.Client{BaseURL: server.URL, APIKey: key}
}

// status is err's HTTP status from the API, and its body; 0 for no API error
func status(err error) (int, string) {
	var apiErr *goapiclient.Error
	if errors.As(err, &apiErr) {
		return apiErr.Status, string(apiErr.Body)
	}
	return 0, ""
}

func expectStatus(t *testing.T, err error, want int, body string) {
	t.Helper()
	if got, gotBody := status(err); got != want || !strings.Contains(gotBody, body) {
		t.Fatalf("want %d containing %q, got %v", want, body, err)
	}
}

func rowsChanged(t *testing.T, want int64) func(model.RowsChanged, error) {
	return func(got model.RowsChanged, err error) {
		t.Helper()
		if err != nil || got.RowsChanged != want {
			t.Fatalf("want %d rows changed, got %+v, %v", want, got, err)
		}
	}
}

// a member's key lists, reads, adds, edits and deletes the org's notes; a bad note changes nothing and says why
func TestNotesApi(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	server, pool := newApiServer(t)
	ada := user(t, pool, USER_EMAIL)
	acme := newOrg(t, pool, "Acme", "editor", app.NotesRead, app.NotesWrite)
	acme.addMember(t, pool, ada)
	c := client(server, apiKey(t, pool, acme, ada))

	notes, err := c.PostNotesQuery(ctx, app.NotesQuery{})
	if err != nil || notes == nil || len(notes) != 0 {
		t.Fatalf("want no notes yet, as [], got %v, %v", notes, err)
	}
	rowsChanged(t, 2)(c.PostNotes(ctx, []app.NoteCreate{{Title: "  Plan  ", Body: "step one\nstep two"}, {Title: "Later", Body: "later"}}))
	if rows := noteRows(t, pool, acme); !slices.Equal(rows, []string{"Later: later", "Plan: step one\nstep two"}) {
		t.Fatalf("want the notes added to Acme, title trimmed, got %v", rows)
	}
	notes, err = c.PostNotesQuery(ctx, app.NotesQuery{Limit: 1})
	if err != nil || len(notes) != 1 {
		t.Fatalf("want one note, got %v, %v", notes, err)
	}
	notes, err = c.PostNotesQuery(ctx, app.NotesQuery{})
	if err != nil || len(notes) != 2 {
		t.Fatalf("want both notes, got %v, %v", notes, err)
	}
	plan := notes[slices.IndexFunc(notes, func(n app.Note) bool { return n.Title == "Plan" })]
	got, err := c.GetNotesId(ctx, plan.Id.String())
	if err != nil || got != plan {
		t.Fatalf("want %+v, got %+v, %v", plan, got, err)
	}

	rowsChanged(t, 1)(c.PatchNotes(ctx, []app.NoteUpdate{{Id: plan.Id, Title: "Plan B", Body: "<b>bold</b>"}}))
	if got, _ := c.GetNotesId(ctx, plan.Id.String()); got.Title != "Plan B" || got.Body != "<b>bold</b>" {
		t.Fatalf("want the note edited, got %+v", got)
	}

	// a note with a problem, a limit out of range, a body that's no request: 400, and nothing changes
	for _, bad := range []app.NoteCreate{{Title: " ", Body: "body"}, {Title: "Title", Body: ""}, {Title: "Title", Body: "a\x00b"}} {
		_, err := c.PostNotes(ctx, []app.NoteCreate{{Title: "Fine", Body: "fine"}, bad})
		expectStatus(t, err, http.StatusBadRequest, "Note 2 of the request: ")
	}
	_, err = c.PatchNotes(ctx, []app.NoteUpdate{{Id: plan.Id, Title: "", Body: "body"}})
	expectStatus(t, err, http.StatusBadRequest, "Note 1 of the request: Enter a title.")
	_, err = c.PostNotesQuery(ctx, app.NotesQuery{Limit: app.NOTES_API_MAX_LIMIT + 1})
	expectStatus(t, err, http.StatusBadRequest, "Use a limit")
	key := c.APIKey
	for _, body := range []string{`[{"title":"x","body":"y","org_id":"` + uuid.NewString() + `"}]`, `{`, `[{"title":"x","body":"` + strings.Repeat("x", app.API_BODY_MAX) + `"}]`} {
		r := httptest.NewRequest(http.MethodPost, BASE_URL+routes.R_ApiV1Notes, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		server.Config.Handler.ServeHTTP(w, r)
		expect(t, w, http.StatusBadRequest, "", `"error"`)
	}
	if rows := noteRows(t, pool, acme); !slices.Equal(rows, []string{"Later: later", "Plan B: <b>bold</b>"}) {
		t.Fatalf("want bad writes to change nothing, got %v", rows)
	}

	// deleting; a note that isn't there is a 404 to read and no row to write
	rowsChanged(t, 1)(c.DeleteNotes(ctx, []app.NoteDelete{{Id: plan.Id}}))
	_, err = c.GetNotesId(ctx, plan.Id.String())
	expectStatus(t, err, http.StatusNotFound, app.MESSAGE_NOT_FOUND)
	rowsChanged(t, 0)(c.DeleteNotes(ctx, []app.NoteDelete{{Id: plan.Id}}))
	rowsChanged(t, 0)(c.PatchNotes(ctx, []app.NoteUpdate{{Id: plan.Id, Title: "Back", Body: "back"}}))
	_, err = c.GetNotesId(ctx, "not-an-id")
	expectStatus(t, err, http.StatusBadRequest, "")
	if rows := noteRows(t, pool, acme); !slices.Equal(rows, []string{"Later: later"}) {
		t.Fatalf("want the note deleted, got %v", rows)
	}
}

// a query pages through every note, newest first, with the last one it answered as the next one's cursor: notes added
// together, created at the same time, go by id
func TestNotesApiPages(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	server, pool := newApiServer(t)
	ada := user(t, pool, USER_EMAIL)
	acme := newOrg(t, pool, "Acme", "editor", app.NotesRead, app.NotesWrite)
	acme.addMember(t, pool, ada)
	c := client(server, apiKey(t, pool, acme, ada))
	rowsChanged(t, 1)(c.PostNotes(ctx, []app.NoteCreate{{Title: "First", Body: "first"}}))
	rowsChanged(t, 4)(c.PostNotes(ctx, []app.NoteCreate{{Title: "A", Body: "a"}, {Title: "B", Body: "b"}, {Title: "C", Body: "c"}, {Title: "D", Body: "d"}}))
	rowsChanged(t, 1)(c.PostNotes(ctx, []app.NoteCreate{{Title: "Last", Body: "last"}}))

	all, err := c.PostNotesQuery(ctx, app.NotesQuery{})
	if err != nil || len(all) != 6 || all[0].Title != "Last" || all[5].Title != "First" {
		t.Fatalf("want all six notes, newest first, got %v, %v", all, err)
	}
	var paged []app.Note
	q := app.NotesQuery{Limit: 4}
	for range 3 {
		page, err := c.PostNotesQuery(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		paged = append(paged, page...)
		if len(page) == 0 {
			break
		}
		last := page[len(page)-1]
		q.BeforeCreatedAt, q.BeforeId = last.CreatedAt, last.Id
	}
	if !slices.Equal(paged, all) {
		t.Fatalf("want pages of 4, 2 and none to be the whole list, got %v, want %v", paged, all)
	}

	_, err = c.PostNotesQuery(ctx, app.NotesQuery{BeforeId: all[0].Id})
	expectStatus(t, err, http.StatusBadRequest, "Give both before_created_at and before_id")
}

// the API signs in only with a valid API key, its user's, in its org
func TestNotesApiNeedsAKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	server, pool := newApiServer(t)
	ada, bob := user(t, pool, USER_EMAIL), user(t, pool, "bob@example.com")
	acme := newOrg(t, pool, "Acme", "editor", app.NotesRead, app.NotesWrite)
	bolt := newOrg(t, pool, "Bolt", "editor", app.NotesRead, app.NotesWrite)
	acme.addMember(t, pool, ada)
	acme.addMember(t, pool, bob)
	bolt.addMember(t, pool, ada)
	key := apiKey(t, pool, acme, ada)
	if _, err := client(server, key).PostNotesQuery(ctx, app.NotesQuery{}); err != nil {
		t.Fatalf("want the key to work, got %v", err)
	}

	secret := key[len(app.API_KEY_PREFIX)+37:]
	invalid := map[string]string{
		"none":            "",
		"not a key":       "nonsense",
		"a wrong secret":  app.API_KEY_PREFIX + acme.id.String() + "_" + strings.Repeat("x", len(secret)),
		"no org":          app.API_KEY_PREFIX + secret,
		"a missing org":   app.API_KEY_PREFIX + uuid.NewString() + "_" + secret,
		"another org":     app.API_KEY_PREFIX + bolt.id.String() + "_" + secret,
		"a bare uuid org": app.API_KEY_PREFIX + uuid.Nil.String() + "_" + secret,
	}
	for name, token := range invalid {
		_, err := client(server, token).PostNotesQuery(ctx, app.NotesQuery{})
		if got, _ := status(err); got != http.StatusUnauthorized {
			t.Fatalf("%s: want 401, got %v", name, err)
		}
		_, err = client(server, token).PostNotes(ctx, []app.NoteCreate{{Title: "Planted", Body: "planted"}})
		if got, _ := status(err); got != http.StatusUnauthorized {
			t.Fatalf("%s: want a write refused 401, got %v", name, err)
		}
	}

	// a browser's session cookie signs nothing in here, so another site can't use it
	b := signIn(t, server.Config.Handler, pool, USER_EMAIL, acme.id)
	r := httptest.NewRequest(http.MethodPost, BASE_URL+routes.R_ApiV1Notes, strings.NewReader(`[{"title":"Planted","body":"planted"}]`))
	expect(t, b.send(r), http.StatusUnauthorized, "", "invalid credentials")

	// a revoked key, or one whose user is inactive or left the org, signs in no one
	revoked := apiKey(t, pool, acme, ada)
	in(t, pool, acme.scope, exec("update api_keys set revoked_at = now() where key_hash = $1", auth.ApiKeyHash(revoked)))
	inactive := apiKey(t, pool, acme, bob)
	in(t, pool, app.OrgScope{}, exec("update users set active = false where id = $1", bob))
	left := apiKey(t, pool, bolt, ada)
	in(t, pool, bolt.scope, exec("delete from memberships where user_id = $1", ada))
	for name, token := range map[string]string{"revoked": revoked, "inactive": inactive, "left": left} {
		_, err := client(server, token).PostNotesQuery(ctx, app.NotesQuery{})
		if got, _ := status(err); got != http.StatusUnauthorized {
			t.Fatalf("%s: want 401, got %v", name, err)
		}
	}
	if rows := noteRows(t, pool, acme); len(rows) != 0 {
		t.Fatalf("want no notes added, got %v", rows)
	}
}

// requests still sending their bodies, one per connection the pool has, hold none of them: others are answered meanwhile
func TestNotesApiSlowBodiesHoldNoConnection(t *testing.T) {
	t.Parallel()
	server, pool := newApiServer(t)
	ada := user(t, pool, USER_EMAIL)
	acme := newOrg(t, pool, "Acme", "editor", app.NotesRead, app.NotesWrite)
	acme.addMember(t, pool, ada)
	key := apiKey(t, pool, acme, ada)
	for range pool.Config().MaxConns {
		conn, err := net.Dial("tcp", server.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		// the server answers 100 Continue once it starts reading the body, which never comes
		fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: app\r\nAuthorization: Bearer %s\r\nContent-Length: 10\r\nExpect: 100-continue\r\n\r\n", routes.R_ApiV1Notes, key)
		if line, err := bufio.NewReader(conn).ReadString('\n'); err != nil || !strings.Contains(line, "100 Continue") {
			t.Fatalf("want the server reading the body, got %q, %v", line, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := client(server, key).PostNotesQuery(ctx, app.NotesQuery{}); err != nil {
		t.Fatalf("want a query answered while others send their bodies, got %v", err)
	}
}

// a key reaches only its org's notes: another org's are missing to it, on every read and write
func TestNotesApiStaysInItsOrg(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	server, pool := newApiServer(t)
	ada := user(t, pool, USER_EMAIL)
	acme := newOrg(t, pool, "Acme", "editor", app.NotesRead, app.NotesWrite)
	bolt := newOrg(t, pool, "Bolt", "editor", app.NotesRead, app.NotesWrite)
	acme.addMember(t, pool, ada)
	bolt.addMember(t, pool, ada)
	acme.addNote(t, pool, "Acme's plan", "acme's body")
	boltNote := bolt.addNote(t, pool, "Bolt's plan", "bolt's body")
	inAcme := client(server, apiKey(t, pool, acme, ada))

	notes, err := inAcme.PostNotesQuery(ctx, app.NotesQuery{})
	if err != nil || len(notes) != 1 || notes[0].Title != "Acme's plan" {
		t.Fatalf("want only Acme's note, got %v, %v", notes, err)
	}
	_, err = inAcme.GetNotesId(ctx, boltNote.String())
	expectStatus(t, err, http.StatusNotFound, app.MESSAGE_NOT_FOUND)
	rowsChanged(t, 0)(inAcme.PatchNotes(ctx, []app.NoteUpdate{{Id: boltNote, Title: "Taken", Body: "taken"}}))
	rowsChanged(t, 0)(inAcme.DeleteNotes(ctx, []app.NoteDelete{{Id: boltNote}}))
	rowsChanged(t, 1)(inAcme.PostNotes(ctx, []app.NoteCreate{{Title: "New plan", Body: "new body"}}))
	if rows := noteRows(t, pool, bolt); !slices.Equal(rows, []string{"Bolt's plan: bolt's body"}) {
		t.Fatalf("want Bolt's notes untouched, got %v", rows)
	}
	if rows := noteRows(t, pool, acme); !slices.Equal(rows, []string{"Acme's plan: acme's body", "New plan: new body"}) {
		t.Fatalf("want the new note in Acme, got %v", rows)
	}

	// the same user's key in Bolt sees Bolt's
	notes, err = client(server, apiKey(t, pool, bolt, ada)).PostNotesQuery(ctx, app.NotesQuery{})
	if err != nil || len(notes) != 1 || notes[0].Id != boltNote {
		t.Fatalf("want only Bolt's note, got %v, %v", notes, err)
	}
}

// reading notes needs notes.read and writing them notes.write, held by the key's user's role in its org
func TestNotesApiNeedsPermissions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	server, pool := newApiServer(t)
	ada, bob, cy := user(t, pool, USER_EMAIL), user(t, pool, "bob@example.com"), user(t, pool, "cy@example.com")
	acme := newOrg(t, pool, "Acme", "reader", app.NotesRead)
	acme.addMember(t, pool, ada)
	bolt := newOrg(t, pool, "Bolt", "nobody")
	bolt.addMember(t, pool, bob)
	cove := newOrg(t, pool, "Cove", "writer", app.NotesWrite)
	cove.addMember(t, pool, cy)
	id := acme.addNote(t, pool, "Plan", "body")

	reader := client(server, apiKey(t, pool, acme, ada))
	if notes, err := reader.PostNotesQuery(ctx, app.NotesQuery{}); err != nil || len(notes) != 1 {
		t.Fatalf("want the reader to list, got %v, %v", notes, err)
	}
	if _, err := reader.GetNotesId(ctx, id.String()); err != nil {
		t.Fatalf("want the reader to read, got %v", err)
	}
	missing := "Missing required permission: 'notes.write'"
	_, err := reader.PostNotes(ctx, []app.NoteCreate{{Title: "Planted", Body: "planted"}})
	expectStatus(t, err, http.StatusForbidden, missing)
	_, err = reader.PatchNotes(ctx, []app.NoteUpdate{{Id: id, Title: "Taken", Body: "taken"}})
	expectStatus(t, err, http.StatusForbidden, missing)
	_, err = reader.DeleteNotes(ctx, []app.NoteDelete{{Id: id}})
	expectStatus(t, err, http.StatusForbidden, missing)
	if rows := noteRows(t, pool, acme); !slices.Equal(rows, []string{"Plan: body"}) {
		t.Fatalf("want Acme's notes unchanged, got %v", rows)
	}

	nobody := client(server, apiKey(t, pool, bolt, bob))
	_, err = nobody.PostNotesQuery(ctx, app.NotesQuery{})
	expectStatus(t, err, http.StatusForbidden, "Missing required permission: 'notes.read'")
	_, err = nobody.GetNotesId(ctx, id.String())
	expectStatus(t, err, http.StatusForbidden, "notes.read")

	// permissions are flat: notes.write alone writes, but doesn't read
	writer := client(server, apiKey(t, pool, cove, cy))
	rowsChanged(t, 1)(writer.PostNotes(ctx, []app.NoteCreate{{Title: "Cove's plan", Body: "cove's body"}}))
	_, err = writer.PostNotesQuery(ctx, app.NotesQuery{})
	expectStatus(t, err, http.StatusForbidden, "notes.read")
}

// scaffoldctl has a command per API route, and calls them with its key from the environment
func TestScaffoldctl(t *testing.T) {
	t.Parallel()
	server, pool := newApiServer(t)
	ada := user(t, pool, USER_EMAIL)
	acme := newOrg(t, pool, "Acme", "editor", app.NotesRead, app.NotesWrite)
	acme.addMember(t, pool, ada)
	env := map[string]string{"SCAFFOLDCTL_API_KEY": apiKey(t, pool, acme, ada), "SCAFFOLDCTL_DOMAIN": strings.TrimPrefix(server.URL, "http://")}
	config := filepath.Join(t.TempDir(), "scaffoldctl")
	if err := os.WriteFile(config, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		code := goapicli.Main(context.Background(), append([]string{"-config", config}, args...), goapicli.IO{
			Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr,
			LookupEnv: func(key string) (string, bool) { v, ok := env[key]; return v, ok },
		})
		return code, stdout.String(), stderr.String()
	}

	code, _, help := run("help")
	commands := []string{}
	for line := range strings.Lines(help[strings.Index(help, "Commands:"):]) {
		if fields := strings.Fields(line); len(fields) == 3 {
			commands = append(commands, strings.Join(fields, " "))
		}
	}
	want := []string{
		"delete-notes DELETE " + routes.R_ApiV1Notes,
		"patch-notes PATCH " + routes.R_ApiV1Notes,
		"post-notes POST " + routes.R_ApiV1Notes,
		"post-notes-query POST " + routes.R_ApiV1NotesQuery,
		"get-notes-id GET " + routes.R_ApiV1NotesId,
	}
	if code != 0 || !slices.Equal(commands, want) {
		t.Fatalf("want the commands %v, got %d %v", want, code, commands)
	}

	if code, out, errOut := run("post-notes", "-title", "Plan", "-body", "step one"); code != 0 || !strings.Contains(out, `"rows_changed": 1`) {
		t.Fatalf("post-notes: %d %q %q", code, out, errOut)
	}
	code, out, errOut := run("post-notes-query", "-limit", "10")
	var notes []app.Note
	if code != 0 || json.Unmarshal([]byte(out), &notes) != nil || len(notes) != 1 || notes[0].Title != "Plan" {
		t.Fatalf("post-notes-query: %d %q %q", code, out, errOut)
	}
	id := notes[0].Id.String()
	if code, out, _ := run("get-notes-id", id); code != 0 || !strings.Contains(out, `"body": "step one"`) {
		t.Fatalf("get-notes-id: %d %q", code, out)
	}
	if code, _, _ := run("patch-notes", "-id", id, "-title", "Plan B", "-body", "step two"); code != 0 {
		t.Fatalf("patch-notes: %d", code)
	}
	if code, _, _ := run("delete-notes", "-id", id); code != 0 {
		t.Fatalf("delete-notes: %d", code)
	}
	if rows := noteRows(t, pool, acme); len(rows) != 0 {
		t.Fatalf("want the note deleted, got %v", rows)
	}
	// the API's refusal fails the run with its answer
	env["SCAFFOLDCTL_API_KEY"] = "nonsense"
	if code, _, errOut := run("post-notes-query"); code != 1 || !strings.Contains(errOut, "401") {
		t.Fatalf("want a bad key refused, got %d %q", code, errOut)
	}
}

// the committed generated files are what cmd/routegen writes from internal/api's routes
func TestApiCodegenIsCurrent(t *testing.T) {
	t.Parallel()
	files, err := api.Files()
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range files {
		got, err := os.ReadFile(filepath.Join("..", path))
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s is stale: run go run ./cmd/routegen (%v)", path, err)
		}
	}
}
