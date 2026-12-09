package ui

import (
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// Makes an industrial looking scrollable list, consider making height configurable if needed
func StyledList(rows ...Node) Node {
	return Div(
		Class("flex max-h-[32rem] flex-col gap-0.5 overflow-y-auto bg-surface"),
		Group(rows),
	)
}

// StyledListRowProps configures a single row in a StyledList.
type StyledListRowProps struct {
	// Main text (primary label, e.g. permission name)
	MainText Node
	// Subtitle text (secondary description, shown below main)
	SubtitleText string
	// Mono text (uppercase tracked label, shown inline next to main)
	MonoText string

	// Left indicator bar color. Pass a Tailwind border color class
	// (e.g. "border-l-success", "border-l-danger", "border-l-warning").
	// If empty, no indicator bar is rendered.
	BarColor string

	// Checkbox configuration
	CheckboxName     string // form field name
	CheckboxValue    string // form field value
	CheckboxChecked  bool   // initial checked state
	CheckboxDisabled bool   // prevents interaction while preserving connected state
	// Datastar expression bound to the checkbox's on:change event.
	// Receives the standard datastar `evt` in scope.
	CheckboxOnChange string
	// Datastar expression bound to on:click. The native toggle is prevented so
	// persisted state remains server-confirmed.
	CheckboxOnClick string

	// Optional extra attributes applied to the row container
	// (e.g. data-show expressions, data-* keys for filtering).
	Extra []Node
}

// StyledListItem renders a single opinionated row: left indicator bar,
// checkbox, main + mono inline header, optional subtitle.
func StyledListItem(p StyledListRowProps) Node {
	indicator := "border-l-2 "
	if p.BarColor != "" {
		indicator += p.BarColor
	} else {
		indicator += "border-l-transparent"
	}

	checkboxAttrs := []Node{
		Name(p.CheckboxName),
		Value(p.CheckboxValue),
	}
	if p.CheckboxChecked {
		checkboxAttrs = append(checkboxAttrs, Checked())
	}
	if p.CheckboxDisabled {
		checkboxAttrs = append(checkboxAttrs, Disabled())
	}
	if p.CheckboxOnChange != "" {
		checkboxAttrs = append(checkboxAttrs, Data("on:change", p.CheckboxOnChange))
	}
	if p.CheckboxOnClick != "" {
		checkboxAttrs = append(checkboxAttrs, Data("on:click", "evt.preventDefault(); "+p.CheckboxOnClick))
	}

	rowAttrs := []Node{
		Class("group flex items-start gap-3 pl-4 pr-4 py-3 cursor-pointer transition-colors hover:bg-fill " + indicator),
	}
	rowAttrs = append(rowAttrs, p.Extra...)

	return Label(
		append(rowAttrs,
			StyledCheckbox("mt-0.5", checkboxAttrs...),
			Div(
				Class("flex-1 min-w-0"),
				Div(
					Class("flex items-baseline gap-2"),
					Span(Class("text-sm font-medium text-fg truncate"), p.MainText),
					If(p.MonoText != "",
						Span(
							Class("shrink-0 font-sans text-[10px] uppercase tracking-widest text-subtle"),
							Text(p.MonoText),
						),
					),
				),
				If(p.SubtitleText != "",
					P(Class("text-xs text-muted mt-0.5 truncate"), Text(p.SubtitleText)),
				),
			),
		)...,
	)
}
