package ui

import (
	lucide "github.com/eduardolat/gomponents-lucide"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// MultiSelectOption is one row of a MultiSelectPopover. Selected and OnClick are JS over the caller's signals.
type MultiSelectOption struct {
	Label    Node
	Selected string
	OnClick  string
}

// MultiSelectAction is a button under a MultiSelectPopover's options, like Select all. Disabled is JS, true
// while the action would change nothing.
type MultiSelectAction struct {
	Label    string
	OnClick  string
	Disabled string
}

// MultiSelectPopoverProps is a compact button that opens a popover of options to check and uncheck, an All
// row first unless AllLabel is empty. The caller owns the state, so the same control filters a server query or
// a page's own signals.
type MultiSelectPopoverProps struct {
	// the wrapper's id, the popover is ID+"Picker"
	ID string
	// JS for the button's text, and the text before Datastar runs
	ButtonText     string
	ButtonFallback string
	AllLabel       string
	AllSelected    string
	AllOnClick     string
	Options        []MultiSelectOption
	// optional buttons in a row under the options
	Footer []MultiSelectAction
}

func MultiSelectPopover(props MultiSelectPopoverProps) Node {
	popoverID := props.ID + "Picker"
	row := func(label Node, selected string, onClick string) Node {
		return Button(Type("button"), Attr("data-arrow-item"), Class("flex w-full cursor-pointer items-center gap-2 px-3 py-2 text-left text-sm hover:bg-fill"),
			Data("attr:aria-pressed", selected),
			Data("on:click", onClick),
			Span(Class("size-4"), lucide.Check(Class("size-4 text-fg"), Data("show", selected))),
			label,
		)
	}
	return Div(ID(props.ID), Class("relative w-fit"), Attr("data-arrow-list-root"),
		Button(Type("button"), Class(CompactActionBtn), Attr("popovertarget", popoverID),
			Span(Data("text", props.ButtonText), Text(props.ButtonFallback)),
			lucide.ChevronDown(Class("size-4 text-muted")),
		),
		Div(ID(popoverID), Attr("popover", "auto"), Class("picker-popover picker-popover-content-width picker-popover-right text-fg"),
			If(props.AllLabel != "", row(Text(props.AllLabel), props.AllSelected, props.AllOnClick)),
			Map(props.Options, func(option MultiSelectOption) Node {
				return row(option.Label, option.Selected, option.OnClick)
			}),
			If(len(props.Footer) > 0, Div(Class("flex justify-end gap-1 border-t border-border p-1"),
				Map(props.Footer, func(action MultiSelectAction) Node {
					return Button(Type("button"), Attr("data-arrow-item"),
						Class("cursor-pointer rounded px-2 py-1 text-xs font-medium hover:bg-fill disabled:cursor-not-allowed disabled:opacity-40"),
						Data("attr:disabled", action.Disabled), Data("on:click", action.OnClick), Text(action.Label))
				}),
			)),
		),
	)
}
