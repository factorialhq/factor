package ui

import "strings"

// ACTION_HEADERS_CALL is how an action sends ui.actionHeaders (uiassets/ui.js). Those headers let the server close
// the action's dialog once the write commits (data-success-close), so a dialog sending one waits for the server
// instead of closing as it fires, see SendsActionHeaders.
const ACTION_HEADERS_CALL = "ui.actionHeaders(el"

// whether action sends ui.actionHeaders
func SendsActionHeaders(action string) bool {
	return strings.Contains(action, ACTION_HEADERS_CALL)
}
