package ui

import (
	lucide "github.com/eduardolat/gomponents-lucide"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

func Backlink(text string, href string) Node {
	return Div(
		Class("flex items-center gap-2 text-sm text-muted"),
		A(
			Href(href),
			Class("inline-flex items-center gap-1 hover:text-fg transition-colors"),
			lucide.ChevronLeft(Class("w-4 h-4")),
			Text(text),
		),
	)
}
