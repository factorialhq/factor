package ui

import (
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

type ToggleSwitchProps struct {
	ID       string
	Label    string
	Checked  bool
	OnChange string
	// shown but not switchable, give the reason beside it
	Disabled bool
	// a line under the label saying what switching does, which makes the label a setting's heading
	Description string
}

func ToggleSwitch(props ToggleSwitchProps) Node {
	return Label(
		Class("inline-flex cursor-pointer items-center gap-2.5 rounded px-1 py-1 text-xs font-medium text-fg has-[:disabled]:cursor-not-allowed has-[:disabled]:opacity-50"),
		Span(
			Class("relative inline-flex h-6 w-11 shrink-0 items-center"),
			Input(
				ID(props.ID),
				Type("checkbox"),
				Attr("role", "switch"),
				Aria("label", props.Label),
				Class("peer sr-only"),
				If(props.Checked, Checked()),
				If(props.Disabled, Disabled()),
				If(props.OnChange != "" && !props.Disabled, Data("on:change", props.OnChange)),
			),
			Span(Class("absolute inset-0 rounded-full border border-border bg-fill transition-colors peer-checked:border-accent-border peer-checked:bg-accent peer-focus-visible:outline-2 peer-focus-visible:outline-offset-2 peer-focus-visible:outline-ring")),
			Span(Class("pointer-events-none absolute left-1 size-4 rounded-full bg-surface shadow-sm transition-transform peer-checked:translate-x-5")),
		),
		If(props.Description == "", Span(Text(props.Label))),
		If(props.Description != "", Span(Class("flex flex-col"),
			Span(Class("text-sm font-semibold"), Text(props.Label)),
			Span(Class("text-xs font-normal text-muted"), Text(props.Description)))),
	)
}
