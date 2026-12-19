package app

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/factorialhq/factor/errs"
	"scaffold/internal/model"

	"github.com/google/uuid"
)

/*
The notes API's data functions (api.go): Session methods, so internal/api's routes name them as method expressions
(Session.NotesApiQuery), and in the shapes pkg/web's standard API handlers take. Like the pages, they name no org: row
level security keeps them to the key's, so another org's note is missing, and a write to it changes no rows. A title is
trimmed, as the pages trim it.
*/

// NOTES_API_MAX_LIMIT is the most notes one query answers. An answer is built in memory, so this bounds it: a note can be
// 80 KB
const NOTES_API_MAX_LIMIT = NOTES_SHOWN

// The API's request types (internal/model)
type (
	NotesQuery = model.NotesQuery
	NoteDelete = model.NoteDelete
)

// NotesApiQuery is a page of the org's notes, newest first: the latest, or those before q's cursor, NOTES_SHOWN of them
// unless q has a limit
func (s Session) NotesApiQuery(q NotesQuery) ([]Note, error) {
	limit := cmp.Or(q.Limit, NOTES_SHOWN)
	if limit < 1 || limit > NOTES_API_MAX_LIMIT {
		return nil, errs.NewValidationError(fmt.Sprintf("Use a limit from 1 to %d.", NOTES_API_MAX_LIMIT))
	}
	if q.BeforeCreatedAt.IsZero() != (q.BeforeId == uuid.Nil) {
		return nil, errs.NewValidationError("Give both before_created_at and before_id, or neither.")
	}
	return NotesListBefore(s, limit, q.BeforeCreatedAt, q.BeforeId)
}

// NotesApiGet is the org's notes with ids, panicking with errNotFound, a 404, when one isn't there
func (s Session) NotesApiGet(ids []uuid.UUID) []Note {
	notes, err := NotesGet(s, ids)
	errs.AssertErrInternal(err, "reading notes")
	if len(notes) < len(ids) {
		panic(errNotFound)
	}
	return notes
}

// NotesApiCreate adds creates to the org, and is how many it added
func (s Session) NotesApiCreate(creates []NoteCreate) (int64, error) {
	for i := range creates {
		creates[i].Title = strings.TrimSpace(creates[i].Title)
		if err := itemProblem(i, creates[i].Title, creates[i].Body); err != nil {
			return 0, err
		}
	}
	notes, err := NotesCreate(s, creates)
	return int64(len(notes)), err
}

// NotesApiUpdate replaces the title and body of the org's notes updates names, and is how many it found
func (s Session) NotesApiUpdate(updates []NoteUpdate) (int64, error) {
	for i := range updates {
		updates[i].Title = strings.TrimSpace(updates[i].Title)
		if err := itemProblem(i, updates[i].Title, updates[i].Body); err != nil {
			return 0, err
		}
	}
	notes, err := NotesUpdate(s, updates)
	return int64(len(notes)), err
}

// itemProblem is the NoteProblem of a request's note i, naming it, nil for none
func itemProblem(i int, title, body string) error {
	if problem := NoteProblem(title, body); problem != "" {
		return errs.NewValidationError(fmt.Sprintf("Note %d of the request: %s", i+1, problem))
	}
	return nil
}

// NotesApiDelete deletes the org's notes deletes names, and is how many it found
func (s Session) NotesApiDelete(deletes []NoteDelete) (int64, error) {
	ids := make([]uuid.UUID, len(deletes))
	for i, d := range deletes {
		ids[i] = d.Id
	}
	return NotesDelete(s, ids)
}
