package ui

import (
	"strings"

	"github.com/factorialhq/factor/ds"

	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// A keyboard shortcut that works from anywhere on the page. Bind a global one through components.Shortcuts, which the
// ? overlay lists, never with a hand written keydown handler. One that only acts on one page's state, like deleting
// its selected dependency, binds with Shortcut.On on that page instead. Esc closing or cancelling something is not a
// shortcut: a plain keydown handler on what it dismisses is fine.
//
// A Mod shortcut (Cmd on a Mac, Ctrl elsewhere) works even while typing, as Cmd+K does from inside a field. Check a
// new one doesn't clash with the browser or a common extension first: those get the key before the page does, as
// 1Password does Mod+\. A bare key is skipped while typing in a field or the editor, and while a modal is open.
type Shortcut struct {
	// KeyboardEvent.key: "[", "?", or a letter, lowercase, for a Mod shortcut
	Key   string
	Mod   bool
	Label string
}

// how tooltips and the ? overlay show it
func (s Shortcut) Hint() string {
	if s.Mod {
		key := strings.ToUpper(s.Key)
		return "⌘" + key + " / Ctrl+" + key
	}
	return s.Key
}

func (s Shortcut) matchExpr() string {
	key := ds.Lit(s.Key).JS()
	// shift isn't checked on a bare key: it's how ? is typed, and [ with shift is {
	if s.Mod {
		return "(evt.metaKey || evt.ctrlKey) && !evt.shiftKey && !evt.altKey && evt.key.toLowerCase() === " + key
	}
	// nor alt: many layouts type [ with Option or AltGr, which Windows reports as Ctrl+Alt, and an alt that changes the
	// character changes evt.key
	return "!evt.metaKey && (!evt.ctrlKey || evt.getModifierState('AltGraph')) && evt.key === " + key +
		" && !evt.target.closest?.('input, textarea, select, [contenteditable]') && !document.querySelector('dialog:modal')"
}

// Runs action when the shortcut is pressed, but not on a held key's repeats, mid IME composition, or when another
// handler already took the key. Its own element, so shortcuts never fight over one data-on:keydown__window attribute.
func (s Shortcut) On(action string) Node {
	return Span(
		Attr("hidden"),
		Data("on:keydown__window", "if ("+s.matchExpr()+" && !evt.repeat && !evt.isComposing && !evt.defaultPrevented) { evt.preventDefault(); "+action+" }"),
	)
}
