package ui

import (
	"github.com/factorialhq/factor/ds"
	"github.com/factorialhq/factor/ui/internal/uidefs"
	"github.com/factorialhq/factor/ui/internal/uisignals"
	"strconv"
	"strings"
	"unicode/utf8"

	lucide "github.com/eduardolat/gomponents-lucide"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

type ClickToEdit struct {
	Text           string
	TextClass      string
	ContainerClass string
	Placeholder    string // Displayed only while an empty multiline field is not being edited.
	Id             string
	OnSubmit       func(ds.Expr[string]) string
	Disabled       bool
	MaxLength      int // Character cap for the input; 0 means no cap.

	multiline bool
}

type ClickToEditArea ClickToEdit

func (c ClickToEdit) Build() Node {
	c.multiline = false
	return c.build()
}

func (c ClickToEditArea) Build() Node {
	c.multiline = true
	return ClickToEdit(c).build()
}

func (x ClickToEdit) handleKeys(S uisignals.ClickToEdit) Node {
	on_submit := ""
	if x.OnSubmit != nil {
		on_submit = x.OnSubmit(S.DraftValue.Expr())
	}

	cond := "evt.key === 'Enter'"
	if x.multiline {
		cond = "evt.key === 'Enter' && !evt.shiftKey"
	}
	return Group{
		Data("on:keydown", Fstr(`
			if (evt.key === 'Escape') {
				evt.preventDefault()
				{{editMode}} = false
			} else if ({{cond}}) {
				evt.preventDefault()
				{{editMode}}=false
				{{onSubmit}}
			}
		`, map[string]string{
			"editMode": S.EditMode.JS(),
			"cond":     cond,
			"onSubmit": on_submit,
		})),
		Data("bind", S.DraftValue.JSName()),
		If(x.MaxLength > 0, MaxLength(strconv.Itoa(x.MaxLength))),
	}
}

// The input's maxlength silently drops further typing, so the counter makes
// the cap visible and turns red once it is reached.
func (x ClickToEdit) lengthCounter(S uisignals.ClickToEdit) Node {
	vars := map[string]string{
		"len": "(" + S.DraftValue.JS() + " || '').length",
		"max": strconv.Itoa(x.MaxLength),
	}
	return Div(
		Class("self-end text-xs tabular-nums"),
		Attr("aria-live", "polite"),
		Data("text", Fstr(`{{len}} >= {{max}} ? {{len}} + '/{{max}} · limit reached' : {{len}} + '/{{max}}'`, vars)),
		Data("class", Fstr(`{'text-subtle': {{len}} < {{max}}, 'text-danger': {{len}} >= {{max}}}`, vars)),
	)
}

func (x ClickToEdit) submitBtn(S uisignals.ClickToEdit) Node {
	on_submit := ""
	if x.OnSubmit != nil {
		on_submit = x.OnSubmit(S.DraftValue.Expr())
	}

	return Data("on:click", Fstr(`
		{{editMode}} = false
		{{on_submit}}
	`, map[string]string{
		"editMode":  S.EditMode.JS(),
		"on_submit": on_submit,
	}))
}

func (x ClickToEdit) cancelBtn(S uisignals.ClickToEdit) Node {
	return Data("on:click", S.EditMode.JS()+"=false")
}

// Signals are only initialized once (live-page morphs must not reset an
// in-progress edit), so the draft is reset to the latest server text here.
func (x ClickToEdit) edit(S uisignals.ClickToEdit, inputId string) Node {
	return Data("on:click", Fstr(`
		{{draft}} = {{value}}
		{{editMode}} = true
		setTimeout(() => document.getElementById({{inputId}})?.focus())
	`, map[string]string{
		"draft":    S.DraftValue.JS(),
		"value":    ds.Lit(x.Text).JS(),
		"editMode": S.EditMode.JS(),
		"inputId":  ds.Lit(inputId).JS(),
	}))
}

// Rough guess at whether the collapsed display will actually clip the text;
// exact wrapping is a browser concern, so this only gates the toggle.
func clickToEditIsClamped(text string) bool {
	return strings.Count(text, "\n") >= 5 || utf8.RuneCountInString(text) > 400
}

func (c ClickToEdit) build() Node {
	unique_id := ds.SafeNamespace(c.Id)
	input_id := unique_id + "Input"
	S := uisignals.ClickToEdit_New(unique_id)

	displayClass := "group flex items-center gap-2 cursor-text"
	textClass := c.TextClass
	submitLabel := "Enter"
	if c.multiline {
		displayClass = "group flex items-start gap-2 py-1 cursor-text"
		textClass += " whitespace-pre-wrap"
		submitLabel = "Save"
	}

	// Keep the pencil beside the text, bounded by the available width.
	// Only the display row shrinks; the editor keeps its full width.
	displayClass += " w-fit max-w-full"

	if c.Disabled {
		return Div(
			Class(c.ContainerClass),
			Span(Class(textClass+" text-muted"), Text(c.Text)),
		)
	}

	return Div(
		Class(c.ContainerClass),
		Data("signals__ifmissing", S.InitExpr(uidefs.ClickToEdit{
			EditMode:   false,
			DraftValue: c.Text,
		}).JS()),
		// display mode
		Div(
			Data("show", "!"+S.EditMode.JS()),
			Class(displayClass),
			If(c.Placeholder != "" && c.Text == "",
				Span(
					Class(textClass+" text-subtle"),
					Text(c.Placeholder),
				),
			),
			Div(
				Class("min-w-0 flex-1"),
				// The text is wrapped so the toggle below always starts a new line;
				// the span itself cannot be `block` because that would beat
				// line-clamp's own display rule.
				Div(
					Span(
						Class(textClass),
						// Collapsed to a few lines with an ellipsis; the toggle below
						// reveals the rest without entering edit mode.
						If(c.multiline, Data("class", Fstr(`{'line-clamp-6': !{{expanded}}}`, map[string]string{
							"expanded": S.Expanded.JS(),
						}))),
						Text(c.Text),
					),
				),
				If(c.multiline && clickToEditIsClamped(c.Text),
					Button(
						Type("button"),
						Class("mt-1 flex cursor-pointer text-xs font-medium text-accent hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-ring rounded-sm"),
						Data("on:click", S.Expanded.JS()+"=!"+S.Expanded.JS()),
						Span(
							Class("inline-flex items-center gap-1"),
							Data("show", "!"+S.Expanded.JS()),
							Text("Show more"),
							lucide.ChevronDown(Class("w-3.5 h-3.5")),
						),
						Span(
							Class("inline-flex items-center gap-1"),
							Data("show", S.Expanded.JS()),
							Text("Show less"),
							lucide.ChevronUp(Class("w-3.5 h-3.5")),
						),
					),
				),
			),
			// A button, not a span, so the affordance is reachable by keyboard.
			Button(
				Type("button"),
				Attr("title", "Edit"),
				Class("px-1 shrink-0 text-subtle opacity-60 group-hover:opacity-100 focus-visible:opacity-100 transition-opacity cursor-pointer focus:outline-none focus-visible:ring-2 focus-visible:ring-ring rounded-sm"),
				lucide.Pencil(Class("w-4 h-4")),
				c.edit(S, input_id),
			),
		),
		// edit mode
		Div(
			Data("show", S.EditMode.JS()),
			Class("flex items-start gap-4"),
			Div(
				Class("flex w-full items-start gap-2"),
				Div(
					Class("flex min-w-0 flex-1 flex-col gap-1"),
					If(c.multiline,
						Textarea(
							ID(input_id),
							// Live-page morphs force textarea values back to the server
							// text, clobbering in-progress typing; data-bind owns the value.
							Attr("data-ignore-morph"),
							c.handleKeys(S),
							Class(c.TextClass+" field-sizing-content min-h-24 max-h-[60vh] overflow-y-auto w-full resize-y rounded-md border border-border bg-bg px-3 py-2 focus:outline-none focus:ring-2 focus:ring-ring"),
							Text(c.Text),
						),
					),
					If(!c.multiline,
						Input(
							ID(input_id),
							Type("text"),
							c.handleKeys(S),
							Class(c.TextClass+" w-full px-2 py-1 bg-bg border border-border focus:outline-none focus:border-ring"),
						),
					),
					If(c.MaxLength > 0, c.lengthCounter(S)),
				),
				// submit button
				Button(
					Class(CompactSelectedActionBtn+" flex-col gap-0.5"),
					Type("button"),
					lucide.Check(Class("w-4 h-4")),
					Span(Class("text-[10px] leading-none text-muted"), Text(submitLabel)),
					c.submitBtn(S),
				),
				// cancel button
				Button(
					Class(CompactActionBtn+" flex-col gap-0.5"),
					Type("button"),
					c.cancelBtn(S),
					lucide.X(Class("w-4 h-4")),
					Span(Class("text-[10px] leading-none text-muted"), Text("Esc")),
				),
			),
		),
	)
}
