package ui

import (
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

func StyledInput(inputId string, labelName string, children ...Node) Node {
	inputAttrs := []Node{
		ID(inputId),
		Name(inputId),
		Class(`mt-1
				px-2 py-1.5
				w-full
				rounded
				border
				border-border
				bg-surface
				text-xs
				font-medium
				text-fg
				outline-none
				transition-colors
				placeholder:text-subtle
				focus:border-accent
				focus:ring-1
				focus:ring-ring
				focus:outline-none
				hover:border-muted`,
		),
	}
	inputAttrs = append(inputAttrs, children...)
	if labelName == "" {
		return Input(inputAttrs...)
	}
	return Label(
		Class("block"),
		Span(
			Class("text-[10px] font-semibold uppercase tracking-wider text-muted"),
			Text(SnakeToDisplay(labelName)),
		),
		Input(inputAttrs...),
	)
}

// SnakeToDisplay is "part_number" as "Part Number"
func SnakeToDisplay(s string) string {
	return cases.Title(language.English).String(strings.ReplaceAll(s, "_", " "))
}
