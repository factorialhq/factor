package ui

import (
	"github.com/aarondl/opt/omit"
	lucide "github.com/eduardolat/gomponents-lucide"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

type PrevNextLink struct {
	Href  string
	Title string
}

// PrevNextNav is a Previous/Next button pair for walking an ordered list, like a procedure's steps.
// A missing side renders disabled. Renders nothing when neither side has a link.
func PrevNextNav(testIDPrefix string, previous, next omit.Val[PrevNextLink]) Node {
	if !previous.IsValue() && !next.IsValue() {
		return nil
	}
	button := func(label string, link omit.Val[PrevNextLink], content ...Node) Node {
		value, ok := link.Get()
		anchor := A(
			Data("testid", testIDPrefix+label),
			If(ok, Href(value.Href)),
			If(!ok, Aria("disabled", "true")),
			Class("flex min-h-9 flex-1 items-center justify-center gap-1 rounded border border-border px-2 text-xs font-medium text-fg hover:bg-fill aria-disabled:pointer-events-none aria-disabled:opacity-40"),
			Group(content),
		)
		if !ok {
			return anchor
		}
		// the link is already focusable, so the wrapper skips NiceTitleTooltip's tabindex to avoid a second tab stop
		return Span(
			Class(niceTooltipWrapperClass),
			anchor,
			Span(Class(niceTooltipBubbleClass+" w-max max-w-64 whitespace-normal"), Text(label+": "+value.Title)),
		)
	}
	return Div(
		Class("grid grid-cols-2 gap-2"),
		button("Previous", previous, lucide.ChevronLeft(Class("size-4")), Text("Previous")),
		button("Next", next, Text("Next"), lucide.ChevronRight(Class("size-4"))),
	)
}
