package live

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/factorialhq/factor/ui"

	"github.com/google/uuid"
)

/*
Presence shows where others are on what a page shows: a data table's cell someone is editing, a data field they're in.
It rides the fast lane (lane.go) to the pages showing its key, like a cell's value, and looks like a document's
carets (see pkg/ui/presence.go, pkg/ui/uiassets/presence.js).

  - A page names itself with a tab id, which its live connection sends (TabHeader) and its presence posts carry
    (FastLane.PresenceHandler). A tab is one person's: the first live connection naming it says whose, and another person's
    doesn't join it. A post for a tab with no live connection here is dropped.
  - The tab is a random id only its page knows (pages see others by an id of their own), so a post naming it is from
    that page: it needs no session or transaction of its own, which a focus moving cell to cell would cost each time.
  - A tab's presence shows on a key only once one of its connections' pages shows the key (the lane tracks it): what a
    page was allowed to render is what its presence may name. Until then it's held, and sent when it does (see track).
  - Pages see a presence by an id of its own, never the tab, which posts as it. A tab's own pages aren't sent it.
  - A page joining gets the presence on what it shows. A tab whose last connection closed is gone after PRESENCE_GRACE,
    unless it reconnects: its page keeps its focus through a dropped connection.

Presence is in memory with the lane, it's never read or written in the database.
*/

// PRESENCE_GRACE is how long a tab's presence outlives its last live connection, for its page to reconnect
const PRESENCE_GRACE = 5 * time.Second

// a presence post's body at most, and its key's and target's lengths. A data table's range of cells, two row|column
// keys of uuids, is 147 long (see data-table.js's announce).
const (
	PRESENCE_POST_MAX_BYTES = 1024
	PRESENCE_KEY_MAX        = 64
	PRESENCE_TARGET_MAX     = 160
)

// tabPresence is a page's presence, see the comment above. Guarded by the FastLane's lock.
type tabPresence struct {
	tab    string
	viewer ViewerInfo
	// what pages see it by, see the comment above
	id string
	// what it's on, target "" when on nothing: its message says so
	key, target string
	message     FastMessage
	// its message on key went to the pages showing key: a page of its showed key when it focused there, or since (see
	// track). A change on key after goes to them too, the last one taking it off.
	shown bool
	// the latest post's, older ones arriving after are dropped
	seq int64
	// its live connections, see joinTab
	subs map[*subscriber]struct{}
}

func newPresenceMessage(p *tabPresence) FastMessage {
	var html strings.Builder
	if err := ui.PresenceMark(p.id, p.key, p.target, ui.PresenceName(p.viewer.Name, p.viewer.Email), ui.PresenceColor(p.viewer.ID)).Render(&html); err != nil {
		panic(err)
	}
	return NewFastPatch(p.key, "presence|"+p.id, "#"+ui.PRESENCE_INBOX_ID, "append", html.String())
}

// the page a live connection is for, "" when it doesn't say
func tabOf(r *http.Request) string {
	tab := r.Header.Get(TabHeader)
	if _, err := uuid.Parse(tab); err != nil {
		return ""
	}
	return tab
}

// joinTab adds a live connection to its page's tab, and sends it the presence on what its page shows
func (l *FastLane) joinTab(sub *subscriber, tab string, viewer ViewerInfo) {
	if tab == "" {
		return
	}
	queued := map[*subscriber][]FastMessage{}
	func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		p := l.tabs[tab]
		if p == nil {
			p = &tabPresence{tab: tab, viewer: viewer, id: uuid.NewString(), subs: map[*subscriber]struct{}{}}
			l.tabs[tab] = p
		} else if p.viewer.ID != viewer.ID {
			return
		}
		p.subs[sub] = struct{}{}
		sub.presence = p
		for key := range l.topics[sub.topic] {
			for _, other := range l.tabs {
				if other != p && other.key == key && other.target != "" && other.shown {
					queued[sub] = append(queued[sub], other.message)
				}
			}
		}
	}()
	pushQueued(queued)
}

// leaveTab drops a closed live connection from its page's tab, which is gone after PRESENCE_GRACE when it was the last
func (l *FastLane) leaveTab(sub *subscriber) {
	l.mu.Lock()
	p := sub.presence
	if p == nil {
		l.mu.Unlock()
		return
	}
	delete(p.subs, sub)
	last := len(p.subs) == 0
	l.mu.Unlock()
	if last {
		l.later(PRESENCE_GRACE, func() { l.tabGone(p) })
	}
}

// tabGone drops a tab no connection came back to, taking its presence off every page
func (l *FastLane) tabGone(p *tabPresence) {
	queued := map[*subscriber][]FastMessage{}
	func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if len(p.subs) > 0 || l.tabs[p.tab] != p {
			return
		}
		delete(l.tabs, p.tab)
		if p.target != "" && p.shown {
			p.target = ""
			p.message = newPresenceMessage(p)
			l.queuePresence(queued, p)
		}
	}()
	pushQueued(queued)
}

/*
focus puts the tab's presence on target of key, or takes it off key when target is "". It goes to the pages showing key
once one of the tab's does, see the comment above.
*/
func (l *FastLane) focus(tab string, key string, target string, seq int64) {
	queued := map[*subscriber][]FastMessage{}
	func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		p := l.tabs[tab]
		if p == nil || seq <= p.seq {
			return
		}
		p.seq = seq
		if key == p.key && target == p.target {
			return
		}
		if p.key != key {
			if p.target != "" && p.shown {
				// off what it was on
				p.target = ""
				p.message = newPresenceMessage(p)
				l.queuePresence(queued, p)
			}
			p.shown = false
		}
		p.key, p.target = key, target
		p.message = newPresenceMessage(p)
		p.shown = p.shown || l.tabShows(p, key)
		if p.shown {
			l.queuePresence(queued, p)
		}
	}()
	pushQueued(queued)
}

// whether a page of the tab shows key
func (l *FastLane) tabShows(p *tabPresence, key string) bool {
	for sub := range p.subs {
		if _, ok := l.topics[sub.topic][key]; ok {
			return true
		}
	}
	return false
}

// queuePresence queues the tab's message on every connection showing its key but its own
func (l *FastLane) queuePresence(queued map[*subscriber][]FastMessage, p *tabPresence) {
	for t := range l.keys[p.key] {
		l.queuePresenceOn(queued, t, p)
	}
}

func (l *FastLane) queuePresenceOn(queued map[*subscriber][]FastMessage, t *topic, p *tabPresence) {
	t.clients.RLock()
	defer t.clients.RUnlock()
	for sub := range t.clients.subscribers {
		if sub.presence != p {
			queued[sub] = append(queued[sub], p.message)
		}
	}
}

/*
presenceShownBy sends the presence on a key a topic now shows: the shown ones to its pages, and a held one of a tab one
of its pages is to every page showing the key, now that it's shown.
*/
func (l *FastLane) presenceShownBy(queued map[*subscriber][]FastMessage, t *topic, key string) {
	for _, p := range l.tabs {
		if p.key != key || p.target == "" {
			continue
		}
		if p.shown {
			l.queuePresenceOn(queued, t, p)
		} else if l.tabShows(p, key) {
			p.shown = true
			l.queuePresence(queued, p)
		}
	}
}

func pushQueued(queued map[*subscriber][]FastMessage) {
	for sub, messages := range queued {
		if sub.fast.push(messages...) {
			sub.kick()
		}
	}
}

type presenceInput struct {
	Tab    string `json:"tab"`
	Key    string `json:"key"`
	Target string `json:"target"`
	Seq    int64  `json:"seq"`
}

// a key is a fast lane key (table:<uuid>, fields:<uuid>), a target what a page names its parts by
func (in presenceInput) valid() bool {
	return in.Key != "" && len(in.Key) <= PRESENCE_KEY_MAX && len(in.Target) <= PRESENCE_TARGET_MAX &&
		!strings.ContainsAny(in.Key+in.Target, "<>&\"'\n")
}

/*
PresenceHandler takes a page's presence, which it posts to ui's PresenceURL (see pkg/ui/assets.go), see the comment
above. A post for a tab with no live connection here is dropped: it has no page to show on, and a page of its
reconnecting posts its focus again (see pkg/ui/uiassets/presence.js).
*/
func (l *FastLane) PresenceHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in presenceInput
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, PRESENCE_POST_MAX_BYTES)).Decode(&in); err != nil || !in.valid() {
			http.Error(w, "invalid presence", http.StatusBadRequest)
			return
		}
		l.focus(in.Tab, in.Key, in.Target, in.Seq)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte("{}"))
	}
}
