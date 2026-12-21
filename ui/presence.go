package ui

import (
	"hash/fnv"

	"github.com/google/uuid"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

/*
Presence is where someone else is on a page: their caret in a document, their ring on a data table cell or a data field
(see uiassets/presence.js), their avatar among the live page's viewers. Each person has one color for all of them, so a
ring reads as the avatar beside it. The look is shared too: .presence-ring, .presence-labels and .presence-label in
ui.css, a document's caret in the main app's tailwind.css.
*/

// PRESENCE_INBOX_ID is the element a live page's connection appends others' presence to, see uiassets/presence.js
const PRESENCE_INBOX_ID = "presence-inbox"

// PRESENCE_COLORS is how many --presence-N colors theme.css defines
const PRESENCE_COLORS = 8

// PresenceColor is the user's color wherever their presence shows, a CSS color
func PresenceColor(userId uuid.UUID) string {
	h := fnv.New32a()
	_, _ = h.Write(userId[:])
	return "var(--presence-" + string(rune('1'+h.Sum32()%PRESENCE_COLORS)) + ")"
}

// PresenceName is what a user's presence is labeled with
func PresenceName(name string, email string) string {
	if name != "" {
		return name
	}
	if email != "" {
		return email
	}
	return "Someone"
}

/*
PresenceHost marks an element where others' presence on key shows, which a page's live connection gets the presence of
(see handlers.FastLane's presence). The element must be positioned (relative): its layer lays rings over it, and the
morph skips the layer, which presence.js fills. The layer sits above plain content but under sticky parts, like a data
table's header and row numbers (z-[5] and up), so a ring scrolled under them goes under them.
*/
func PresenceHost(key string) Node {
	return Group{
		Data("presence-key", key),
		Div(Data("presence-layer", ""), Attr("data-ignore-morph", ""), Aria("hidden", "true"),
			Class("pointer-events-none absolute inset-0 z-[3]")),
	}
}

// PresenceTarget marks what in a PresenceHost someone's focus is on, named the same on every page showing it
func PresenceTarget(target string) Node {
	return Data("presence-target", target)
}

/*
PresenceMark is someone's presence as a live page's connection sends it to the inbox (PRESENCE_INBOX_ID): who, in their
color, is on target of what key names. An empty target is them gone from key. id is theirs on one page, the same in each
of its marks: a newer one replaces it.
*/
func PresenceMark(id string, key string, target string, name string, color string) Node {
	return Template(Data("presence", id), Data("key", key), Data("target", target), Data("name", name), Data("color", color))
}
