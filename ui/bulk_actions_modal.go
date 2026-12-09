package ui

import (
	"fmt"

	lucide "github.com/eduardolat/gomponents-lucide"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

func StdBulkActionTitleArea(title string, subtitle string) Node {
	return Div(
		Class("p-5"),
		Div(
			Class("flex items-center justify-between gap-3"),
			Span(
				Class(StyleClsTitle),
				Span(Class("p-3"), DiamondIcon("")),
				Text(title),
			),
			Span(Class(StyleClsUppercaseMono), Text("Bulk Edit")),
		),
		P(Class(StyleClsSubTitle), Text(subtitle)),
	)
}

// an action's own view, in place of the action list, for actions that need input before they run.
// show is the Datastar expression for when it is open, back the expression that returns to the list
func StdBulkActionView(show string, back string, title Node, body ...Node) Node {
	return Div(
		Data("show", show), Style("display: none"),
		Class("flex flex-col"),
		Div(
			Class("flex items-center justify-between gap-3 p-3"),
			Div(
				Class("flex min-w-0 items-center gap-1"),
				Button(Type("button"), Class("-m-1 p-2 text-muted hover:text-fg"),
					Aria("label", "Back"), Title("Back"), Data("target-label", "Back"),
					Data("on:click", back),
					lucide.ChevronLeft(Class("size-5")),
				),
				Span(Class(StyleClsTitle), title),
			),
			Span(Class(StyleClsUppercaseMono), Text("Bulk Edit")),
		),
		Div(Class("flex flex-col gap-3 border-t border-border p-3"), Group(body)),
	)
}

func StdBulkActionRowStyle(border_cls string) string {
	switch border_cls {
	case "border-transparent", "border-success", "border-danger":
	default:
		panic("Invalid StdBulkAction border_cls.")
	}
	return fmt.Sprintf(
		"%s %s hover:opacity-50 border-l p-3 cursor-pointer",
		border_cls, StyleClsUppercaseMono,
	)
}
func StdBulkActionContent(icon_func func(...Node) Node, text string) Node {
	return Div(
		Class("inline-block"),
		icon_func(Class("inline-block pr-1 mr-2")),
		Div(Class("inline-block mt-1"), Text(text)),
	)
}
