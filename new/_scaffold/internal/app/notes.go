package app

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/factorialhq/factor/errs"
	"github.com/factorialhq/factor/live"
	"github.com/factorialhq/factor/web"
	"scaffold/internal/model"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

/*
Notes, the example org-owned resource (schema/app/notes.sql): a title and a body. The list needs NotesRead; adding,
editing and deleting need NotesWrite, and a role that writes should also hold NotesRead, as a saved form goes back to
the list. Its queries name no org: row level security keeps them to the session's, so a note of another org is as
missing as one that never was (404). The pages are plain forms, each posting to its own URL, and answering a valid
post with a redirect to the list, which is live: a change made anywhere shows in every open list (notes_live.go).
*/

const (
	R_NOTE_NEW    = "/notes/new"
	R_NOTE        = "/notes/{id}"
	R_NOTE_DELETE = "/notes/{id}/delete"

	// NOTES_SHOWN is how many notes the notes page lists, the latest
	NOTES_SHOWN = 200

	NOTE_TITLE_MAX_LENGTH = 200    // characters
	NOTE_BODY_MAX_LENGTH  = 20_000 // characters
	// NOTE_FORM_MAX bounds a note's form, in bytes: room for NOTE_BODY_MAX_LENGTH characters percent-encoded
	NOTE_FORM_MAX = 256 << 10
)

// The notes' types, shared with the API (internal/model)
type (
	Note       = model.Note
	NoteCreate = model.NoteCreate
	NoteUpdate = model.NoteUpdate
)

// NoteProblem is what's wrong with a note's title and body, "" for nothing
func NoteProblem(title string, body string) string {
	// Postgres text takes neither (22021)
	if !utf8.ValidString(title+body) || strings.ContainsRune(title+body, 0) {
		return "Use only text: the note has characters that aren't."
	}
	if strings.TrimSpace(title) == "" {
		return "Enter a title."
	}
	if utf8.RuneCountInString(title) > NOTE_TITLE_MAX_LENGTH {
		return fmt.Sprintf("Use a title of at most %d characters.", NOTE_TITLE_MAX_LENGTH)
	}
	if strings.TrimSpace(body) == "" {
		return "Enter the note's text."
	}
	if utf8.RuneCountInString(body) > NOTE_BODY_MAX_LENGTH {
		return fmt.Sprintf("Keep the note to %d characters.", NOTE_BODY_MAX_LENGTH)
	}
	return ""
}

const NOTE_COLUMNS = "id, title, body, created_at"

func collectNotes(rows pgx.Rows, err error) ([]Note, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Note, error) {
		var n Note
		err := row.Scan(&n.Id, &n.Title, &n.Body, &n.CreatedAt)
		return n, err
	})
}

// NotesList is the session org's latest notes, at most limit, newest first
func NotesList(s Session, limit int) ([]Note, error) {
	return NotesListBefore(s, limit, time.Time{}, uuid.Nil)
}

// NotesListBefore is NotesList of the notes listed after the note created at createdAt with id: all of them when
// createdAt is zero
func NotesListBefore(s Session, limit int, createdAt time.Time, id uuid.UUID) ([]Note, error) {
	if createdAt.IsZero() {
		return collectNotes(s.tx.Query(s.ctx, "select "+NOTE_COLUMNS+" from notes order by created_at desc, id desc limit $1", limit))
	}
	return collectNotes(s.tx.Query(s.ctx, "select "+NOTE_COLUMNS+` from notes where (created_at, id) < ($2, $3)
		order by created_at desc, id desc limit $1`, limit, createdAt, id))
}

// NotesGet is the session org's notes with ids, in no particular order: an id that isn't one of them is left out
func NotesGet(s Session, ids []uuid.UUID) ([]Note, error) {
	return collectNotes(s.tx.Query(s.ctx, "select "+NOTE_COLUMNS+" from notes where id = any($1)", ids))
}

// NotesCreate adds creates to the session's org, and returns them in no particular order. A note with a NoteProblem is
// an errs.ValidationError, and adds none.
func NotesCreate(s Session, creates []NoteCreate) ([]Note, error) {
	titles, bodies := make([]string, len(creates)), make([]string, len(creates))
	for i, c := range creates {
		if problem := NoteProblem(c.Title, c.Body); problem != "" {
			return nil, errs.NewValidationError(problem)
		}
		titles[i], bodies[i] = c.Title, c.Body
	}
	return collectNotes(s.tx.Query(s.ctx, `insert into notes(title, body) select * from unnest($1::text[], $2::text[])
		returning `+NOTE_COLUMNS, titles, bodies))
}

// NotesUpdate replaces the title and body of the session org's notes updates names, and returns those it found, in no
// particular order. A note with a NoteProblem, or an id named twice, is an errs.ValidationError, and changes none.
func NotesUpdate(s Session, updates []NoteUpdate) ([]Note, error) {
	ids, titles, bodies := make([]uuid.UUID, len(updates)), make([]string, len(updates)), make([]string, len(updates))
	seen := make(map[uuid.UUID]bool, len(updates))
	for i, u := range updates {
		if problem := NoteProblem(u.Title, u.Body); problem != "" {
			return nil, errs.NewValidationError(problem)
		}
		if seen[u.Id] {
			return nil, errs.NewValidationError("Update each note once.")
		}
		seen[u.Id] = true
		ids[i], titles[i], bodies[i] = u.Id, u.Title, u.Body
	}
	return collectNotes(s.tx.Query(s.ctx, `update notes n set title = u.title, body = u.body
		from unnest($1::uuid[], $2::text[], $3::text[]) as u(id, title, body)
		where n.id = u.id
		returning n.id, n.title, n.body, n.created_at`, ids, titles, bodies))
}

// NotesDelete deletes the session org's notes with ids, and returns how many it found
func NotesDelete(s Session, ids []uuid.UUID) (int64, error) {
	tag, err := s.tx.Exec(s.ctx, "delete from notes where id = any($1)", ids)
	return tag.RowsAffected(), err
}

// mountNotes mounts the notes pages, on routes that resolveScope runs on
func (a *App) mountNotes(r chi.Router) {
	r.Get(R_NOTES, a.readWith(NotesRead, notesPage))
	r.Get(R_NOTE_NEW, a.readWith(NotesWrite, newNotePage))
	r.Post(R_NOTE_NEW, a.writeWith(NotesWrite, NOTE_FORM_MAX, createNote))
	r.Get(R_NOTE, a.readWith(NotesWrite, editNotePage))
	r.Post(R_NOTE, a.writeWith(NotesWrite, NOTE_FORM_MAX, updateNote))
	r.Post(R_NOTE_DELETE, a.writeWith(NotesWrite, NOTE_FORM_MAX, deleteNote))
}

// notePath is route (R_NOTE, R_NOTE_DELETE) for note id
func notePath(route string, id uuid.UUID) string {
	return strings.Replace(route, "{id}", id.String(), 1)
}

// noteId is the note the request's route names, errNotFound when it names none
func noteId(r *http.Request) (uuid.UUID, error) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		return uuid.Nil, errNotFound
	}
	return id, nil
}

// notesPage lists the org's latest notes, each linking to its page when the user may edit it, kept live (notes_live.go)
func notesPage(req web.RequestContext[Session]) web.ReadHandlerOutput {
	notes, err := NotesList(req.Session, NOTES_SHOWN)
	errs.AssertErrInternal(err, "reading notes")
	// after the read, so a frame read before it is skipped (live.RenderedHeader)
	rendered := time.Now()
	canWrite, err := req.Session.Can(NotesWrite)
	errs.AssertErrInternal(err, "checking a permission")
	return renderRead(signedInPage("Notes", R_NOTES,
		H1(Text("Notes")),
		live.Connect(notesLiveURL(notesTopic{OrgId: req.Session.OrgId, CanWrite: canWrite}), rendered),
		notesListPatch(notes, canWrite),
	))
}

func notesList(notes []Note, canWrite bool) Node {
	action := P(A(Href(R_NOTE_NEW), Text("New note")))
	if !canWrite {
		action = P(Text(fmt.Sprintf("Adding, editing and deleting notes needs the %s permission.", NotesWrite)))
	}
	if len(notes) == 0 {
		return Group{action, P(Text("No notes yet."))}
	}
	items := make([]Node, len(notes))
	for i, n := range notes {
		title := Text(n.Title)
		if canWrite {
			title = A(Href(notePath(R_NOTE, n.Id)), Text(n.Title))
		}
		items[i] = Li(H2(title), P(Style("white-space: pre-wrap"), Text(n.Body)))
	}
	return Group{action, Ul(items...)}
}

func newNotePage(req web.RequestContext[Session]) web.ReadHandlerOutput {
	return renderRead(noteFormPage(uuid.Nil, NoteCreate{}, ""))
}

// editNotePage is a note's form, filled in, with deleting it
func editNotePage(req web.RequestContext[Session]) web.ReadHandlerOutput {
	id, err := noteId(req.Request)
	if err != nil {
		panic(err)
	}
	notes, err := NotesGet(req.Session, []uuid.UUID{id})
	errs.AssertErrInternal(err, "reading a note")
	if len(notes) == 0 {
		panic(errNotFound)
	}
	return renderRead(noteFormPage(id, NoteCreate{Title: notes[0].Title, Body: notes[0].Body}, ""))
}

// noteFormPage is the form adding a note, or for a non-nil id editing it, filled in with note, and saying problem when
// not ""
func noteFormPage(id uuid.UUID, note NoteCreate, problem string) Node {
	title, action, submit := "New note", R_NOTE_NEW, "Add note"
	var deleteForm Node
	if id != uuid.Nil {
		title, action, submit = "Edit note", notePath(R_NOTE, id), "Save"
		deleteForm = FormEl(Method("post"), Action(notePath(R_NOTE_DELETE, id)), Button(Type("submit"), Text("Delete note")))
	}
	var message Node
	if problem != "" {
		message = P(Role("alert"), Text(problem))
	}
	return signedInPage(title, "",
		H1(Text(title)),
		message,
		FormEl(Method("post"), Action(action),
			Label(For("title"), Text("Title")),
			Input(ID("title"), Name("title"), Value(note.Title), Required()),
			Label(For("body"), Text("Note")),
			Textarea(ID("body"), Name("body"), Rows("8"), Required(),
				// HTML drops a newline right after the tag: without this one, a body's own leading newline
				Text("\n"+note.Body)),
			Button(Type("submit"), Text(submit))),
		deleteForm,
		P(A(Href(R_NOTES), Text("Back to notes"))),
	)
}

// noteForm is the posted form's note, its title trimmed. Browsers post a textarea's line breaks as CRLF: they're stored,
// and counted against NOTE_BODY_MAX_LENGTH, as the one character they were typed as.
func noteForm(r *http.Request) NoteCreate {
	return NoteCreate{
		Title: strings.TrimSpace(r.PostForm.Get("title")),
		Body:  strings.ReplaceAll(r.PostForm.Get("body"), "\r\n", "\n"),
	}
}

// invalidNote is the form page again, saying why err refused note, or false when err isn't a validation error
func invalidNote(id uuid.UUID, note NoteCreate, err error) (writeOutput, bool) {
	var invalid *errs.ValidationError
	if !errors.As(err, &invalid) {
		return writeOutput{}, false
	}
	return writeOutput{Status: http.StatusUnprocessableEntity, Page: noteFormPage(id, note, invalid.Message)}, true
}

func createNote(req web.RequestContext[Session]) (writeOutput, error) {
	note := noteForm(req.Request)
	_, err := NotesCreate(req.Session, []NoteCreate{note})
	if out, ok := invalidNote(uuid.Nil, note, err); ok {
		return out, nil
	}
	return writeOutput{Redirect: R_NOTES}, err
}

func updateNote(req web.RequestContext[Session]) (writeOutput, error) {
	id, err := noteId(req.Request)
	if err != nil {
		return writeOutput{}, err
	}
	note := noteForm(req.Request)
	updated, err := NotesUpdate(req.Session, []NoteUpdate{{Id: id, Title: note.Title, Body: note.Body}})
	if out, ok := invalidNote(id, note, err); ok {
		return out, nil
	}
	if err == nil && len(updated) == 0 {
		err = errNotFound
	}
	return writeOutput{Redirect: R_NOTES}, err
}

func deleteNote(req web.RequestContext[Session]) (writeOutput, error) {
	id, err := noteId(req.Request)
	if err != nil {
		return writeOutput{}, err
	}
	n, err := NotesDelete(req.Session, []uuid.UUID{id})
	if err == nil && n == 0 {
		err = errNotFound
	}
	return writeOutput{Redirect: R_NOTES}, err
}
