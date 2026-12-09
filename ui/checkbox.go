package ui

import (
	"strings"

	lucide "github.com/eduardolat/gomponents-lucide"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

func StyledCheckbox(extra_classes string, attrs ...Node) Node {
	return styledCheckbox("h-4 w-4", "h-4 w-4", extra_classes, "", attrs...)
}

// StyledCheckboxLarge is StyledCheckbox with a bigger box to hit, for values recorded on a tablet
func StyledCheckboxLarge(attrs ...Node) Node {
	return styledCheckbox("h-5 w-5", "h-4 w-4", "", "disabled:opacity-50", attrs...)
}

func styledCheckbox(size string, iconSize string, extra_classes string, input_classes string, attrs ...Node) Node {
	return Span(
		Class(strings.Join([]string{
			"relative cursor-pointer inline-grid shrink-0 place-items-center " + size,
			extra_classes,
		}, " ")),
		Input(
			append([]Node{
				Type("checkbox"),
				AutoComplete("off"),
				Class(strings.Join([]string{
					"peer cursor-pointer appearance-none disabled:cursor-not-allowed " + size + " " + input_classes,
					"border border-border bg-surface",
					"transition-colors duration-100",
					"hover:border-blue-600",
					"checked:border-blue-600 checked:bg-blue-600",
					"focus-visible:outline-2 focus-visible:outline-ring focus-visible:outline-offset-2",
				}, " ")),
			}, attrs...)...,
		),
		lucide.Check(Class(
			"pointer-events-none absolute inset-0 m-auto text-white font-bold opacity-0 transition-opacity duration-100 peer-checked:opacity-100 "+iconSize,
		)),
	)
}
