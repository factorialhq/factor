package ui

import (
	"fmt"

	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

type BadgeVariant int

const (
	DANGER BadgeVariant = iota
	SUCCESS
	WARNING
	INACTIVE
	INFO
)

func Badge(colorVariable BadgeVariant, inner Node) Node {
	// available color variables are defined in our tailwind config.
	// we use semantic colors like 'primary', 'background', 'danger' etc, instead of coupling directly to a specific color like 'green'
	// Need to explicitly say the full class name in a string literal
	// for tailwind to pick it up, can't template it out.
	text_class := "text-subtle-700"
	bg_class := "bg-subtle-100"
	switch colorVariable {
	case DANGER:
		text_class = "text-danger-700"
		bg_class = "bg-danger-100"
	case SUCCESS:
		text_class = "text-success-700"
		bg_class = "bg-success-100"
	case WARNING:
		text_class = "text-warning-700"
		bg_class = "bg-warning-100"
	case INACTIVE:
		text_class = "text-fg"
		bg_class = "bg-surface"
	case INFO:
		text_class = "text-accent-soft-fg"
		bg_class = "bg-accent-soft"
	}

	return Span(
		Class(fmt.Sprintf(`
		inline-flex
		items-center
		justify-center
		whitespace-nowrap
		rounded
		text-[10px]
		leading-none
		%v
		px-1.5
		py-0.5
		%v
		`, text_class, bg_class)),
		inner,
	)
}
