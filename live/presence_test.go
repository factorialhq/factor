package live

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// a lane whose graces run when the test says, see leaveTab
func presenceLane() (*FastLane, func()) {
	lane := NewFastLane()
	var later []func()
	lane.later = func(_ time.Duration, f func()) { later = append(later, f) }
	return lane, func() {
		run := later
		later = nil
		for _, f := range run {
			f()
		}
	}
}

func presenceUser(name string) ViewerInfo {
	return ViewerInfo{ID: uuid.New(), Name: name}
}

// a page's live connection, joined to its tab
func tabSubscribed(lane *FastLane, t *topic, tab string, user ViewerInfo) *subscriber {
	sub := subscribed(t)
	lane.joinTab(sub, tab, user)
	return sub
}

func leave(lane *FastLane, sub *subscriber) {
	sub.topic.clients.Lock()
	delete(sub.topic.clients.subscribers, sub)
	sub.topic.clients.Unlock()
	lane.leaveTab(sub)
}

func presenceFrames(sub *subscriber) []string {
	out := []string{}
	for _, m := range sub.fast.take() {
		out = append(out, string(m.frame))
	}
	return out
}

func TestPresenceGoesToOtherPagesShowingTheKey(t *testing.T) {
	lane, _ := presenceLane()
	grace, other := presenceUser("Grace Liu"), presenceUser("Maya Ortiz")
	showsA, showsB := newTopic(), newTopic()
	lane.track(showsA, []string{"table:a"})
	lane.track(showsB, []string{"table:b"})
	tab, otherTab := uuid.NewString(), uuid.NewString()
	own := tabSubscribed(lane, showsA, tab, grace)
	sameTable := tabSubscribed(lane, showsA, otherTab, other)
	elsewhere := subscribed(showsB)

	lane.focus(tab, "table:a", "row|col", 1)
	got := presenceFrames(sameTable)
	if len(got) != 1 || !strings.Contains(got[0], `data-target="row|col"`) || !strings.Contains(got[0], "Grace Liu") ||
		!strings.Contains(got[0], "#presence-inbox") {
		t.Fatalf("a page showing the table gets who's where, got %v", got)
	}
	if strings.Contains(got[0], tab) {
		t.Fatal("pages never see the tab, which posts as it")
	}
	if n := len(presenceFrames(own)); n != 0 {
		t.Fatalf("the tab's own page isn't sent its presence, got %d", n)
	}
	if n := len(presenceFrames(elsewhere)); n != 0 {
		t.Fatalf("a page not showing the table gets nothing, got %d", n)
	}
	if len(lane.recent) != 0 {
		t.Fatalf("presence isn't kept for replay, which would count against a table's cells: %v", lane.recent)
	}

	// an older post arriving late, and one for a tab with no live connection here
	lane.focus(tab, "table:a", "old|cell", 1)
	lane.focus(uuid.NewString(), "table:a", "x|y", 1)
	if n := len(presenceFrames(sameTable)); n != 0 {
		t.Fatalf("neither moves a presence, got %d", n)
	}

	// moving to another key takes it off the one it was on
	lane.track(showsA, []string{"table:a", "fields:f"})
	presenceFrames(sameTable)
	lane.focus(tab, "fields:f", "dataFieldX", 3)
	got = presenceFrames(sameTable)
	if len(got) != 2 || !strings.Contains(got[0], `data-key="table:a" data-target=""`) || !strings.Contains(got[1], `data-target="dataFieldX"`) {
		t.Fatalf("off the table, then on the field, got %v", got)
	}
}

func TestPresenceWaitsForItsPageToShowTheKey(t *testing.T) {
	lane, _ := presenceLane()
	grace := presenceUser("Grace Liu")
	page, other := newTopic(), newTopic()
	lane.track(other, []string{"table:a"})
	viewer := subscribed(other)
	tab := uuid.NewString()
	tabSubscribed(lane, page, tab, grace)

	lane.focus(tab, "table:a", "row|col", 1)
	if n := len(presenceFrames(viewer)); n != 0 {
		t.Fatalf("held while no page of the tab shows the key, got %d", n)
	}
	lane.track(page, []string{"table:a"})
	if got := presenceFrames(viewer); len(got) != 1 || !strings.Contains(got[0], `data-target="row|col"`) {
		t.Fatalf("sent once its page shows the key, got %v", got)
	}
}

func TestPresenceIsSentToPagesJoining(t *testing.T) {
	lane, _ := presenceLane()
	grace := presenceUser("Grace Liu")
	page, later := newTopic(), newTopic()
	lane.track(page, []string{"table:a"})
	tab := uuid.NewString()
	tabSubscribed(lane, page, tab, grace)
	lane.focus(tab, "table:a", "row|col", 1)

	joined := tabSubscribed(lane, page, uuid.NewString(), presenceUser("Maya Ortiz"))
	if got := presenceFrames(joined); len(got) != 1 || !strings.Contains(got[0], "Grace Liu") {
		t.Fatalf("a viewer joining a page gets the presence on it, got %v", got)
	}
	viewer := subscribed(later)
	lane.track(later, []string{"table:a"})
	if got := presenceFrames(viewer); len(got) != 1 {
		t.Fatalf("a page that starts showing the key gets the presence on it, got %v", got)
	}
	lane.track(later, []string{"table:a"})
	if n := len(presenceFrames(viewer)); n != 0 {
		t.Fatalf("and not again each tick, got %d", n)
	}
}

func TestPresenceOutlivesAReconnectButNotAClose(t *testing.T) {
	lane, runLater := presenceLane()
	grace := presenceUser("Grace Liu")
	page := newTopic()
	lane.track(page, []string{"table:a"})
	viewer := subscribed(page)
	tab := uuid.NewString()
	conn := tabSubscribed(lane, page, tab, grace)
	lane.focus(tab, "table:a", "row|col", 1)
	presenceFrames(viewer)

	// the connection drops and the page reconnects within the grace
	leave(lane, conn)
	conn = tabSubscribed(lane, page, tab, grace)
	runLater()
	if n := len(presenceFrames(viewer)); n != 0 {
		t.Fatalf("a reconnect keeps the presence, got %d", n)
	}
	if lane.tabs[tab] == nil {
		t.Fatal("the tab is still there")
	}

	// the page closes
	leave(lane, conn)
	if n := len(presenceFrames(viewer)); n != 0 {
		t.Fatalf("held through the grace, got %d", n)
	}
	runLater()
	if got := presenceFrames(viewer); len(got) != 1 || !strings.Contains(got[0], `data-target=""`) {
		t.Fatalf("gone after it, got %v", got)
	}
	if lane.tabs[tab] != nil {
		t.Fatal("the tab is dropped")
	}
}

func TestPresenceTabIsOneUsers(t *testing.T) {
	lane, _ := presenceLane()
	grace, other := presenceUser("Grace Liu"), presenceUser("Maya Ortiz")
	page := newTopic()
	lane.track(page, []string{"table:a"})
	tab := uuid.NewString()
	tabSubscribed(lane, page, tab, grace)
	stolen := tabSubscribed(lane, page, tab, other)
	if stolen.presence != nil {
		t.Fatal("another user's connection doesn't join the tab")
	}
}

// a presence that went out is taken off, even after its page stopped showing the key
func TestPresenceGoesOffWhereItShowed(t *testing.T) {
	lane, runLater := presenceLane()
	grace := presenceUser("Grace Liu")
	page, other := newTopic(), newTopic()
	lane.track(page, []string{"table:a"})
	lane.track(other, []string{"table:a"})
	viewer := subscribed(other)
	tab := uuid.NewString()
	conn := tabSubscribed(lane, page, tab, grace)
	lane.focus(tab, "table:a", "row|col", 1)
	presenceFrames(viewer)

	lane.track(page, nil)
	lane.focus(tab, "table:a", "", 2)
	if got := presenceFrames(viewer); len(got) != 1 || !strings.Contains(got[0], `data-target=""`) {
		t.Fatalf("a blur after the page stopped showing the key, got %v", got)
	}

	lane.track(page, []string{"table:a"})
	lane.focus(tab, "table:a", "row|col", 3)
	presenceFrames(viewer)
	lane.track(page, nil)
	leave(lane, conn)
	runLater()
	if got := presenceFrames(viewer); len(got) != 1 || !strings.Contains(got[0], `data-target=""`) {
		t.Fatalf("the page closing after it stopped showing the key, got %v", got)
	}
}

func TestPresenceInputIsBounded(t *testing.T) {
	for name, in := range map[string]presenceInput{
		"no key":      {Key: ""},
		"long key":    {Key: strings.Repeat("k", PRESENCE_KEY_MAX+1)},
		"long target": {Key: "table:a", Target: strings.Repeat("t", PRESENCE_TARGET_MAX+1)},
		"markup":      {Key: "table:a", Target: `"><script>`},
	} {
		if in.valid() {
			t.Fatalf("%s is refused", name)
		}
	}
	if !(presenceInput{Key: "table:a", Target: "row|col"}).valid() {
		t.Fatal("a cell is fine")
	}
}
