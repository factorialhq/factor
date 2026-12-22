package app

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/auth/login"
	"github.com/factorialhq/factor/errs"
	"github.com/factorialhq/factor/live"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

/*
The notes list is live (pkg/live), the worked example of a live page: notesPage connects to R_NOTES_LIVE (live.Connect),
and every tick (Config.LiveTickInterval, live.DefaultTickInterval by default) a loop reads the notes of every org a list
is open on, in one transaction, and patches the lists whose notes changed. A note added, edited or deleted anywhere
shows in every open list within a tick, no reload. Each tick reads and hashes up to NOTES_SHOWN whole notes per org with
a list open: cheap for a starter, but a page showing more, or bigger rows, should read a version (an updated_at, a
counter) and its rows only when it moved (live.Parts).

A list's topic (notesTopic) is in its URL, which live.Page's ParseID reads; authorizeNotesLive first checks that it's
the one the viewer's notes page shows: their org, with edit links only when they may write. Another live page follows
the same steps: a topic in its URL, a check of it, a Load reading every open topic at once in its org's scope.
*/

const (
	R_NOTES_LIVE = "/live/notes"
	// NOTES_LIST_ID is the element a live notes list's frames patch
	NOTES_LIST_ID = "notes-list"
	// LIVE_SESSIONS_INTERVAL is how often the viewers of open live pages are checked (liveSessionsValid): how long a
	// page signed out elsewhere, or whose viewer lost access, keeps its updates
	LIVE_SESSIONS_INTERVAL = 30 * time.Second
	// LIVE_SESSIONS_TIMEOUT bounds each check, so a hung connection skips it instead of stalling the loop
	LIVE_SESSIONS_TIMEOUT = 10 * time.Second
)

// liveViewer is a live page's viewer, its signed-in user
type liveViewer struct {
	auth.User
}

func (v liveViewer) LiveViewer() live.ViewerInfo {
	return live.ViewerInfo{ID: v.Id, Name: v.Name, Email: v.Email}
}

/*
startLive is the server the app's live pages are on: a page connecting is signed in by resolveScope, and its stream ends
once stopping closes (shutdown), or once a loop checking every LIVE_SESSIONS_INTERVAL finds its viewer may no longer
see it (liveSessionsValid).
*/
func (a *App) startLive(stopping <-chan struct{}) *live.Server[liveViewer] {
	srv := live.New(live.Config[liveViewer]{
		Pool:         a.Pool,
		TickInterval: a.Cfg.LiveTickInterval,
		Stopping:     stopping,
		Authenticate: a.liveAuthenticate,
	})
	interval := cmp.Or(a.Cfg.LiveSessionsInterval, LIVE_SESSIONS_INTERVAL)
	// Loop ends once stopping closes, and survives its panics
	go srv.Sessions().Loop(interval, func(keys []string) ([]string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), LIVE_SESSIONS_TIMEOUT)
		defer cancel()
		return Tx(ctx, a.Pool, false, func(s Session) ([]string, error) { return liveSessionsValid(s, keys) })
	})
	return srv
}

/*
liveSessionsValid are which of the live stream keys (liveStreamKey) may still see their pages: their login session still
signed in, its user a member of the stream's org with a role holding NotesRead, as the notes list is the only live page.
It checks the stream's org, not the one the session picked since: a viewer removed from the org whose list they have
open loses it even while another org of theirs would let them read notes. The rest's streams end, their pages
reconnect, and authorizeNotesLive checks them again: sent to sign in, refused, or let back in if they still may. So a
viewer removed from the org, or whose role lost NotesRead, stops getting notes within a check. It checks, it doesn't
refresh: a page left open doesn't keep its session alive.

Three queries per open key, in one transaction bounded by LIVE_SESSIONS_TIMEOUT: fine for a starter's numbers of
viewers. A check that fails or times out ends no stream (live.Sessions keeps them all, so a database blip doesn't sign
everyone out), so while checks keep failing, a viewer who lost access keeps getting notes. With many viewers, read the
keys' sessions and memberships in one query instead.
*/
func liveSessionsValid(s Session, keys []string) ([]string, error) {
	valid := []string{}
	for _, key := range keys {
		sessionKey, org, ok := parseLiveStreamKey(key)
		if !ok {
			continue
		}
		user, err := auth.Postgres{}.LoginSessionUser(s, sessionKey)
		if errors.Is(err, auth.ErrLoginSessionNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		// the stream's org, on the same transaction
		scoped, err := newSession(WithScope(s.ctx, OrgScope{User: user, OrgId: org}), s.tx)
		if err != nil {
			return nil, err
		}
		read, err := scoped.Can(NotesRead)
		if err != nil {
			return nil, err
		}
		if read {
			valid = append(valid, key)
		}
	}
	return valid, nil
}

// liveStreamKey is the key live.Sessions tracks a stream under: its login session and the org it shows, which
// liveSessionsValid checks. A session key is base64url, so has no space.
func liveStreamKey(sessionKey string, org uuid.UUID) string {
	return sessionKey + " " + org.String()
}

// parseLiveStreamKey is the login session and org of a liveStreamKey
func parseLiveStreamKey(key string) (string, uuid.UUID, bool) {
	sessionKey, orgText, ok := strings.Cut(key, " ")
	if !ok {
		return "", uuid.Nil, false
	}
	org, err := uuid.Parse(orgText)
	return sessionKey, org, err == nil
}

// liveAuthenticate is a live page's viewer, signed in by resolveScope, and its stream's key (liveStreamKey): their
// login session and its org, which authorizeNotesLive lets a list connect to only when it's its topic's. Signed out,
// the page is sent to sign in.
func (a *App) liveAuthenticate(w http.ResponseWriter, r *http.Request) (liveViewer, string, error) {
	scope := ScopeFrom(r.Context())
	if scope.User.Id == uuid.Nil {
		a.refusals.BrowserInvalidCredentials(w, r)
		return liveViewer{}, "", errSignedOut
	}
	return liveViewer{scope.User}, liveStreamKey(login.SessionKey(r), scope.OrgId), nil
}

// errSignedOut is a live page's connection signed in as no one, sent to sign in
var errSignedOut = errors.New("signed out")

// notesTopic is what a live notes list shows: its org's notes, linking to their pages when CanWrite
type notesTopic struct {
	OrgId    uuid.UUID
	CanWrite bool
}

// notesLiveURL is where a list showing topic connects
func notesLiveURL(topic notesTopic) string {
	query := url.Values{"org": {topic.OrgId.String()}, "write": {strconv.FormatBool(topic.CanWrite)}}
	return R_NOTES_LIVE + "?" + query.Encode()
}

// parseNotesTopic is the topic in a live notes list's URL. It does no I/O, see live.Page's ParseID.
func parseNotesTopic(r *http.Request) (notesTopic, error) {
	query := r.URL.Query()
	org, err := uuid.Parse(query.Get("org"))
	if err != nil {
		return notesTopic{}, err
	}
	write, err := strconv.ParseBool(query.Get("write"))
	return notesTopic{OrgId: org, CanWrite: write}, err
}

// notesLive is what a live notes list shows
type notesLive struct {
	Topic notesTopic
	Notes []Note
}

// mountNotesLive mounts R_NOTES_LIVE on srv, on routes that resolveScope runs on
func (a *App) mountNotesLive(r chi.Router, srv *live.Server[liveViewer]) {
	r.Post(R_NOTES_LIVE, a.authorizeNotesLive(live.Handle(srv, live.Page[notesTopic, notesLive, liveViewer]{
		Name:    "notes",
		ParseID: parseNotesTopic,
		// a batch per org, as row level security scopes a transaction to one
		BatchKey: func(topic notesTopic) string { return topic.OrgId.String() },
		Load: func(ctx context.Context, tx pgx.Tx, topics []notesTopic) []notesLive {
			// the tick's transaction, scoped to the batch's org like a request's (NewSession)
			s := NewSession(WithScope(ctx, OrgScope{OrgId: topics[0].OrgId}), tx)
			notes, err := NotesList(s, NOTES_SHOWN)
			errs.AssertErrInternal(err, "reading notes")
			lists := make([]notesLive, len(topics))
			for i, topic := range topics {
				lists[i] = notesLive{Topic: topic, Notes: notes}
			}
			return lists
		},
		ID: func(list notesLive) notesTopic { return list.Topic },
		Render: func(list notesLive, _ []liveViewer) Node {
			return notesListPatch(list.Notes, list.Topic.CanWrite)
		},
	})))
}

/*
authorizeNotesLive lets a live notes list connect when its topic is the one the viewer's notes page would show now:
their org, which they may read notes in, with edit links just when they may write them. Signed out, the page is sent to
sign in; a topic that isn't theirs, another org picked since or a role changed, is refused for good (live.Reject), as
reconnecting can't change it: reloading the page connects it to its new topic. A failed check answers 503, which the
page retries. Once connected, liveSessionsValid ends the stream of a viewer who lost NotesRead; one who lost only
NotesWrite keeps their edit links until they reload, and the edits they lead to are refused.
*/
func (a *App) authorizeNotesLive(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ScopeFrom(r.Context()).User.Id == uuid.Nil {
			a.refusals.BrowserInvalidCredentials(w, r)
			return
		}
		topic, err := parseNotesTopic(r)
		if err != nil {
			live.Reject(w)
			return
		}
		shown, err := Tx(r.Context(), a.Pool, false, func(s Session) (bool, error) {
			read, err := s.Can(NotesRead)
			if err != nil || !read {
				return false, err
			}
			write, err := s.Can(NotesWrite)
			return s.OrgId == topic.OrgId && write == topic.CanWrite, err
		})
		switch {
		case err != nil:
			http.Error(w, "Checking the notes list failed, retrying", http.StatusServiceUnavailable)
		case !shown:
			live.Reject(w)
		default:
			next(w, r)
		}
	}
}

// notesListPatch is the notes list as its live frames patch it
func notesListPatch(notes []Note, canWrite bool) Node {
	return Div(ID(NOTES_LIST_ID), notesList(notes, canWrite))
}
