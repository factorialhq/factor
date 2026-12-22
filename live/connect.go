package live

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// CONNECTION_ID is the id of the element Connect renders, whose fetches pkg/ui's presence.js watches
const CONNECTION_ID = "live-page-connection"

/*
Connect connects the page it's on to its live route at url, a Handle: a Datastar @post with ConnectOptions. The element
skips morphs, so a frame patching the page around it never reconnects it. Put it outside what the frames patch, with
Datastar's script on the page.
*/
func Connect(url string, rendered time.Time) gomponents.Node {
	// JSON, not strconv.Quote: Go escapes aren't all valid JS
	urlJS, _ := json.Marshal(url)
	script := fmt.Sprintf(`@post(%s, %s)`, urlJS, ConnectOptions(rendered))
	return Span(ID(CONNECTION_ID), gomponents.Attr("data-ignore-morph", ""), Data("init", script))
}

/*
ConnectOptions are the options of a live connection's Datastar @post: it retries for good, every answer but a 204
(Reject) or a redirect (retry:'always') and every network error (retryMaxCount, which Datastar's default stops at 10
in a row), stays open while the tab is hidden, and sends when the page read what it shows (RenderedHeader, rendered; the zero time for
unknown) and its presence tab (TabHeader).
*/
func ConnectOptions(rendered time.Time) string {
	renderedMs := ""
	if !rendered.IsZero() {
		renderedMs = strconv.FormatInt(rendered.UnixMilli(), 10)
	}
	renderedJS, _ := json.Marshal(renderedMs)
	return fmt.Sprintf(`{openWhenHidden: true, requestCancellation: 'cleanup', retry: 'always', retryMaxCount: Infinity, headers: {'%s': %s, '%s': window.presence?.tab ?? ''}}`,
		RenderedHeader, renderedJS, TabHeader)
}
