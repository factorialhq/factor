package tests

import (
	"context"
	"html"
	"io/fs"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/factorialhq/factor/pgtestdb"
	"scaffold/internal/app"
	"scaffold/internal/config"
	"scaffold/internal/migrations"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// notePath is route (app.R_NOTE, app.R_NOTE_DELETE) for note id
func notePath(route string, id uuid.UUID) string {
	return strings.Replace(route, "{id}", id.String(), 1)
}

func noteValues(title string, body string) url.Values {
	return url.Values{"title": {title}, "body": {body}}
}

// noteRows are the title and body of each of the org's notes, by title
func noteRows(t *testing.T, pool *pgxpool.Pool, o org) []string {
	t.Helper()
	return in(t, pool, o.scope, query[string]("select title || ': ' || body from notes order by title"))
}

// a member who may write notes lists, adds, edits and deletes them; a bad form changes nothing and says why
func TestNotesPages(t *testing.T) {
	t.Parallel()
	handler, pool := newOrgApp(t)
	ada := user(t, pool, USER_EMAIL)
	acme := newOrg(t, pool, "Acme", "editor", app.NotesRead, app.NotesWrite)
	acme.addMember(t, pool, ada)
	b := signIn(t, handler, pool, USER_EMAIL, acme.id)

	list := b.do(http.MethodGet, app.R_NOTES, nil)
	expect(t, list, http.StatusOK, "", "No notes yet.")
	expect(t, list, http.StatusOK, "", `href="`+app.R_NOTE_NEW+`"`)
	expect(t, b.do(http.MethodGet, app.R_NOTE_NEW, nil), http.StatusOK, "", `<form method="post" action="`+app.R_NOTE_NEW+`"`)

	// adding: the title is trimmed, the body kept as typed
	expect(t, b.do(http.MethodPost, app.R_NOTE_NEW, noteValues("  Plan  ", "step one\nstep two")), http.StatusSeeOther, app.R_NOTES, "")
	if rows := noteRows(t, pool, acme); !slices.Equal(rows, []string{"Plan: step one\nstep two"}) {
		t.Fatalf("want the note added to Acme, got %v", rows)
	}
	id := in(t, pool, acme.scope, query[uuid.UUID]("select id from notes"))[0]
	list = b.do(http.MethodGet, app.R_NOTES, nil)
	expect(t, list, http.StatusOK, "", `<a href="`+notePath(app.R_NOTE, id)+`">Plan</a>`)
	expect(t, list, http.StatusOK, "", "step one\nstep two")

	invalid := []struct {
		title, body, problem string
	}{
		{"", "body", "Enter a title."},
		{"   ", "body", "Enter a title."},
		{"Title", "", "Enter the note&#39;s text."},
		{"Title", " \n ", "Enter the note&#39;s text."},
		{strings.Repeat("x", app.NOTE_TITLE_MAX_LENGTH+1), "body", "at most 200 characters"},
		{"Title", strings.Repeat("x", app.NOTE_BODY_MAX_LENGTH+1), "20000 characters"},
		// Postgres text refuses NUL and invalid UTF-8: the form says so, not a 500
		{"Title", "a\x00b", "Use only text"},
		{"Ti\xfftle", "body", "Use only text"},
	}
	for _, c := range invalid {
		page := b.do(http.MethodPost, app.R_NOTE_NEW, noteValues(c.title, c.body))
		expect(t, page, http.StatusUnprocessableEntity, "", c.problem)
		// what was typed stays in the form
		if c.body == "body" && !strings.Contains(page.Body.String(), ">\nbody</textarea>") {
			t.Fatalf("want the refused form filled in again: %s", page.Body.String())
		}
	}
	if rows := noteRows(t, pool, acme); len(rows) != 1 {
		t.Fatalf("want invalid notes not added, got %v", rows)
	}

	// editing
	edit := b.do(http.MethodGet, notePath(app.R_NOTE, id), nil)
	expect(t, edit, http.StatusOK, "", `value="Plan"`)
	expect(t, edit, http.StatusOK, "", ">\nstep one\nstep two</textarea>")
	expect(t, edit, http.StatusOK, "", `action="`+notePath(app.R_NOTE_DELETE, id)+`"`)
	expect(t, b.do(http.MethodPost, notePath(app.R_NOTE, id), noteValues("Plan B", "<b>bold</b> move")), http.StatusSeeOther, app.R_NOTES, "")
	if rows := noteRows(t, pool, acme); !slices.Equal(rows, []string{"Plan B: <b>bold</b> move"}) {
		t.Fatalf("want the note edited, got %v", rows)
	}
	expect(t, b.do(http.MethodGet, app.R_NOTES, nil), http.StatusOK, "", html.EscapeString("<b>bold</b> move"))
	expect(t, b.do(http.MethodPost, notePath(app.R_NOTE, id), noteValues("Plan C", "")), http.StatusUnprocessableEntity, "", "Enter the note&#39;s text.")
	if rows := noteRows(t, pool, acme); !slices.Equal(rows, []string{"Plan B: <b>bold</b> move"}) {
		t.Fatalf("want an invalid edit to change nothing, got %v", rows)
	}

	// line breaks, posted as CRLF, are kept as typed and count once; a leading one survives the edit form
	lines := strings.Repeat("\n", app.NOTE_BODY_MAX_LENGTH/2) + strings.Repeat("x", app.NOTE_BODY_MAX_LENGTH/2)
	expect(t, b.do(http.MethodPost, notePath(app.R_NOTE, id), noteValues("Plan B", strings.ReplaceAll(lines, "\n", "\r\n"))), http.StatusSeeOther, app.R_NOTES, "")
	if rows := noteRows(t, pool, acme); !slices.Equal(rows, []string{"Plan B: " + lines}) {
		t.Fatalf("want the line breaks kept as typed")
	}
	expect(t, b.do(http.MethodGet, notePath(app.R_NOTE, id), nil), http.StatusOK, "", ">\n"+lines+"</textarea>")
	expect(t, b.do(http.MethodPost, notePath(app.R_NOTE, id), noteValues("Plan B", "<b>bold</b> move")), http.StatusSeeOther, app.R_NOTES, "")

	// a form from another site is refused before anything else
	crossSite := signIn(t, handler, pool, USER_EMAIL, acme.id)
	crossSite.origin = "https://elsewhere.test"
	expect(t, crossSite.do(http.MethodPost, app.R_NOTE_NEW, noteValues("Planted", "planted")), http.StatusForbidden, "", "")
	expect(t, crossSite.do(http.MethodPost, notePath(app.R_NOTE, id), noteValues("Taken", "taken")), http.StatusForbidden, "", "")
	expect(t, crossSite.do(http.MethodPost, notePath(app.R_NOTE_DELETE, id), url.Values{}), http.StatusForbidden, "", "")
	if rows := noteRows(t, pool, acme); !slices.Equal(rows, []string{"Plan B: <b>bold</b> move"}) {
		t.Fatalf("want cross-site posts to change nothing, got %v", rows)
	}

	// deleting
	expect(t, b.do(http.MethodPost, notePath(app.R_NOTE_DELETE, id), url.Values{}), http.StatusSeeOther, app.R_NOTES, "")
	if rows := noteRows(t, pool, acme); len(rows) != 0 {
		t.Fatalf("want the note deleted, got %v", rows)
	}
	expect(t, b.do(http.MethodGet, app.R_NOTES, nil), http.StatusOK, "", "No notes yet.")

	// a note that isn't there, or an id that's no id
	for _, missing := range []string{id.String(), uuid.Must(uuid.NewV7()).String(), "not-an-id"} {
		path := strings.Replace(app.R_NOTE, "{id}", missing, 1)
		expect(t, b.do(http.MethodGet, path, nil), http.StatusNotFound, "", app.MESSAGE_NOT_FOUND)
		expect(t, b.do(http.MethodPost, path, noteValues("Title", "body")), http.StatusNotFound, "", app.MESSAGE_NOT_FOUND)
		expect(t, b.do(http.MethodPost, strings.Replace(app.R_NOTE_DELETE, "{id}", missing, 1), url.Values{}), http.StatusNotFound, "", app.MESSAGE_NOT_FOUND)
	}
}

// a member reaches only their org's notes: another org's are missing to them, on every page and write
func TestNotesStayInTheirOrg(t *testing.T) {
	t.Parallel()
	handler, pool := newOrgApp(t)
	ada, bob := user(t, pool, USER_EMAIL), user(t, pool, "bob@example.com")
	acme := newOrg(t, pool, "Acme", "editor", app.NotesRead, app.NotesWrite)
	bolt := newOrg(t, pool, "Bolt", "editor", app.NotesRead, app.NotesWrite)
	acme.addMember(t, pool, ada)
	bolt.addMember(t, pool, bob)
	acmeNote := acme.addNote(t, pool, "Acme's plan", "acme's body")
	boltNote := bolt.addNote(t, pool, "Bolt's plan", "bolt's body")
	inAcme := signIn(t, handler, pool, USER_EMAIL, acme.id)

	list := inAcme.do(http.MethodGet, app.R_NOTES, nil)
	expect(t, list, http.StatusOK, "", notePath(app.R_NOTE, acmeNote))
	if body := list.Body.String(); strings.Contains(body, "Bolt") || strings.Contains(body, boltNote.String()) {
		t.Fatalf("want none of Bolt's notes on Acme's page: %s", body)
	}
	expect(t, inAcme.do(http.MethodGet, notePath(app.R_NOTE, boltNote), nil), http.StatusNotFound, "", app.MESSAGE_NOT_FOUND)
	expect(t, inAcme.do(http.MethodPost, notePath(app.R_NOTE, boltNote), noteValues("Taken", "taken")), http.StatusNotFound, "", app.MESSAGE_NOT_FOUND)
	expect(t, inAcme.do(http.MethodPost, notePath(app.R_NOTE_DELETE, boltNote), url.Values{}), http.StatusNotFound, "", app.MESSAGE_NOT_FOUND)
	if rows := noteRows(t, pool, bolt); !slices.Equal(rows, []string{"Bolt's plan: bolt's body"}) {
		t.Fatalf("want Bolt's note untouched, got %v", rows)
	}

	// a note added in Acme is Acme's, whatever the form says
	form := noteValues("New plan", "new body")
	form.Set("org_id", bolt.id.String())
	expect(t, inAcme.do(http.MethodPost, app.R_NOTE_NEW, form), http.StatusSeeOther, app.R_NOTES, "")
	if rows := noteRows(t, pool, acme); !slices.Equal(rows, []string{"Acme's plan: acme's body", "New plan: new body"}) {
		t.Fatalf("want the new note in Acme, got %v", rows)
	}
	if rows := noteRows(t, pool, bolt); len(rows) != 1 {
		t.Fatalf("want Bolt's notes as they were, got %v", rows)
	}
	// and Bob, in Bolt, sees only Bolt's
	inBolt := signIn(t, handler, pool, "bob@example.com", bolt.id)
	list = inBolt.do(http.MethodGet, app.R_NOTES, nil)
	expect(t, list, http.StatusOK, "", "Bolt&#39;s plan")
	if body := list.Body.String(); strings.Contains(body, "Acme") || strings.Contains(body, acmeNote.String()) {
		t.Fatalf("want none of Acme's notes on Bolt's page: %s", list.Body.String())
	}
	expect(t, inBolt.do(http.MethodGet, notePath(app.R_NOTE, acmeNote), nil), http.StatusNotFound, "", app.MESSAGE_NOT_FOUND)
}

// reading notes needs notes.read, and adding, editing and deleting them notes.write; signed out, nothing
func TestNotesNeedPermissions(t *testing.T) {
	t.Parallel()
	handler, pool := newOrgApp(t)
	ada, bob := user(t, pool, USER_EMAIL), user(t, pool, "bob@example.com")
	acme := newOrg(t, pool, "Acme", "reader", app.NotesRead)
	acme.addMember(t, pool, ada)
	bolt := newOrg(t, pool, "Bolt", "nobody")
	bolt.addMember(t, pool, bob)
	id := acme.addNote(t, pool, "Plan", "body")
	unchanged := func() {
		t.Helper()
		if rows := noteRows(t, pool, acme); !slices.Equal(rows, []string{"Plan: body"}) {
			t.Fatalf("want Acme's notes unchanged, got %v", rows)
		}
	}

	// a reader lists notes, without links to change them, and is told why
	reader := signIn(t, handler, pool, USER_EMAIL, acme.id)
	list := reader.do(http.MethodGet, app.R_NOTES, nil)
	expect(t, list, http.StatusOK, "", "needs the notes.write permission")
	if body := list.Body.String(); strings.Contains(body, app.R_NOTE_NEW) || strings.Contains(body, notePath(app.R_NOTE, id)) {
		t.Fatalf("want no links to add or edit notes for a reader: %s", body)
	}
	missing := "Missing required permission: notes.write"
	expect(t, reader.do(http.MethodGet, app.R_NOTE_NEW, nil), http.StatusForbidden, "", missing)
	expect(t, reader.do(http.MethodGet, notePath(app.R_NOTE, id), nil), http.StatusForbidden, "", missing)
	expect(t, reader.do(http.MethodPost, app.R_NOTE_NEW, noteValues("Planted", "planted")), http.StatusForbidden, "", missing)
	expect(t, reader.do(http.MethodPost, notePath(app.R_NOTE, id), noteValues("Taken", "taken")), http.StatusForbidden, "", missing)
	expect(t, reader.do(http.MethodPost, notePath(app.R_NOTE_DELETE, id), url.Values{}), http.StatusForbidden, "", missing)
	unchanged()

	// no notes permission at all
	nobody := signIn(t, handler, pool, "bob@example.com", bolt.id)
	expect(t, nobody.do(http.MethodGet, app.R_NOTES, nil), http.StatusForbidden, "", "Missing required permission: notes.read")
	expect(t, nobody.do(http.MethodPost, app.R_NOTE_NEW, noteValues("Planted", "planted")), http.StatusForbidden, "", missing)

	// signed out: pages go to sign in, coming back after; writes too, and change nothing
	out := newBrowser(t, handler)
	expect(t, out.do(http.MethodGet, app.R_NOTES, nil), http.StatusFound, app.R_LOGIN+"?next="+url.QueryEscape(app.R_NOTES), "")
	expect(t, out.do(http.MethodGet, app.R_NOTE_NEW, nil), http.StatusFound, app.R_LOGIN+"?next="+url.QueryEscape(app.R_NOTE_NEW), "")
	expect(t, out.do(http.MethodPost, app.R_NOTE_NEW, noteValues("Planted", "planted")), http.StatusFound, app.R_LOGIN, "")
	expect(t, out.do(http.MethodPost, notePath(app.R_NOTE, id), noteValues("Taken", "taken")), http.StatusFound, app.R_LOGIN, "")
	expect(t, out.do(http.MethodPost, notePath(app.R_NOTE_DELETE, id), url.Values{}), http.StatusFound, app.R_LOGIN, "")
	unchanged()

	// granting notes.write lets the reader write
	in(t, pool, acme.scope, exec(`insert into role_permissions(role_id, permission_id)
		select $1, id from permissions where name = $2`, acme.roleId, string(app.NotesWrite)))
	expect(t, reader.do(http.MethodPost, notePath(app.R_NOTE, id), noteValues("Plan B", "body")), http.StatusSeeOther, app.R_NOTES, "")
	if rows := noteRows(t, pool, acme); !slices.Equal(rows, []string{"Plan B: body"}) {
		t.Fatalf("want the note edited once notes.write is granted, got %v", rows)
	}

	// permissions are flat: notes.write alone writes, but the list it lands on still needs notes.read
	cove := newOrg(t, pool, "Cove", "writer", app.NotesWrite)
	cove.addMember(t, pool, user(t, pool, "cy@example.com"))
	writer := signIn(t, handler, pool, "cy@example.com", cove.id)
	expect(t, writer.do(http.MethodPost, app.R_NOTE_NEW, noteValues("Cove's plan", "cove's body")), http.StatusSeeOther, app.R_NOTES, "")
	expect(t, writer.do(http.MethodGet, app.R_NOTES, nil), http.StatusForbidden, "", "Missing required permission: notes.read")
	if rows := noteRows(t, pool, cove); !slices.Equal(rows, []string{"Cove's plan: cove's body"}) {
		t.Fatalf("want the writer's note added, got %v", rows)
	}
}

// a note from before notes had titles gets its first line as one
func TestNoteTitlesMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	before := fstest.MapFS{}
	names, err := fs.Glob(migrations.Files(), "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if name >= "006" {
			continue
		}
		content, err := fs.ReadFile(migrations.Files(), name)
		if err != nil {
			t.Fatal(err)
		}
		before[name] = &fstest.MapFile{Data: content}
	}
	// dropped with the run's other databases, in TestMain
	database := pgtestdb.RunName(runPrefix, strconv.FormatInt(databases.Add(1), 10))
	if err := migrations.Run(ctx, before, databaseURL, database, true, "", nil); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{BaseUrl: BASE_URL}
	cfg.BootstrapDbUrl, cfg.AppDb = databaseURL, database
	pool, err := app.NewPool(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	acme := newOrg(t, pool, "Acme", "member", app.NotesRead)
	in(t, pool, acme.scope, exec("insert into notes(body) values ($1), ($2), ($3)", "\n  first \r\nsecond", strings.Repeat("x", 300), "\n \n"))
	if err := migrations.Run(ctx, migrations.Files(), databaseURL, database, false, "", app.SyncOwnerPermissions); err != nil {
		t.Fatal(err)
	}
	titles := in(t, pool, acme.scope, query[string]("select title from notes order by title"))
	if want := []string{"Untitled", "first", strings.Repeat("x", 200)}; !slices.Equal(slices.Sorted(slices.Values(titles)), want) {
		t.Fatalf("want titles %v, got %v", want, titles)
	}
}

// signing up makes an owner who may add notes in their personal org
func TestOwnerWritesNotes(t *testing.T) {
	t.Parallel()
	handler, _, pool, _ := newPasswordApp(t)
	b := newBrowser(t, handler)
	expect(t, signUp(b, "grace@example.com", PASSWORD), http.StatusSeeOther, app.R_PASSWORD_LOGIN+"?signup=done", "")
	in(t, pool, app.OrgScope{}, exec("update users set active = true where email = 'grace@example.com'"))
	expect(t, passwordLogin(b, app.R_PASSWORD_LOGIN, "grace@example.com", PASSWORD), http.StatusSeeOther, app.R_HOME, "")
	expect(t, b.do(http.MethodPost, app.R_NOTE_NEW, noteValues("Mine", "my note")), http.StatusSeeOther, app.R_NOTES, "")
	expect(t, b.do(http.MethodGet, app.R_NOTES, nil), http.StatusOK, "", "my note")
}
