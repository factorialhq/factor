package ui

import (
	"cmp"
	"fmt"

	"github.com/factorialhq/factor/ds"

	lucide "github.com/eduardolat/gomponents-lucide"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// ConfirmButtonProps configures a button that opens a confirmation modal
// before firing a Datastar action. Use for safety-critical operations
// (deletes, state transitions, irreversible writes) where an accidental
// click would be costly.
type ConfirmButtonProps struct {
	// ModalId must be unique on the page; used as the <dialog> id.
	ModalId string

	// Label is the text on the trigger button (e.g. "Delete", "Stop Line").
	Label string
	// Icon is an optional leading icon for the trigger button, TrailingIcon one after its label.
	Icon         Node
	TrailingIcon Node
	// TriggerClass overrides the default trigger button styling.
	TriggerClass string
	// TriggerAriaLabel labels icon-only trigger buttons.
	TriggerAriaLabel string

	// Header / MonoHeader / Subtitle / MonoFooter mirror FormModal's layout
	// so confirm dialogs feel consistent with form dialogs in the app.
	Header     Node
	MonoHeader string // e.g. "DESTRUCTIVE", "IRREVERSIBLE", "SAFETY-CRITICAL"
	Subtitle   string
	MonoFooter string // e.g. "OP-1042 / LINE-3"

	// ConfirmLabel is the text on the confirm button. Defaults to "Confirm".
	ConfirmLabel string
	// DismissLabel is the text on the button closing the dialog without acting. Defaults to "Cancel": set it when
	// the action itself is a cancel, so the two can't be confused.
	DismissLabel string

	// Action is the raw Datastar expression fired on confirm, e.g.
	//   "@delete('/api/widgets/42')"
	//   "@patch('/api/line/stop', {contentType: 'form'})"
	//   "@post('/api/jobs/abort')"
	// The component appends the dialog .close() call automatically.
	Action string

	// Destructive switches the trigger + confirm buttons to danger styling
	// and shows a warning icon in the header.
	Destructive bool

	// Body is optional content under the subtitle, for when the choice needs
	// more than a sentence of context.
	Body Node
	// SecondaryLabel / SecondaryAction add a second way to confirm, shown
	// between Cancel and the confirm button, e.g. "Release holds" beside
	// "Keep holds". The dialog .close() call is appended like Action's.
	SecondaryLabel  string
	SecondaryAction string
	// ExtraActions are more ways to confirm, shown between Cancel and the
	// secondary button, for a choice of more than two outcomes.
	ExtraActions []ConfirmDialogAction
	// TestId, when set, tags the dialog as TestId and its buttons as
	// TestId+"Confirm" / TestId+"Secondary".
	TestId string
	// DisabledReason, when set, disables the trigger and says why on hover,
	// instead of letting the action fail after the confirm.
	DisabledReason string
}

// ConfirmDialogAction is one more way to confirm a ConfirmDialog. Its dialog
// .close() call is appended like Action's.
type ConfirmDialogAction struct {
	Label  string
	Action string
	// TestId tags the button, when set
	TestId string
	// Destructive gives it danger styling
	Destructive bool
}

func ConfirmButton(p ConfirmButtonProps) Node {
	triggerClass := PrimaryActionBtn
	if p.Destructive {
		triggerClass = DangerActionBtn
	}
	if p.TriggerClass != "" {
		triggerClass = p.TriggerClass
	}

	trigger := Button(
		Type("button"),
		If(p.DisabledReason == "", Data("on:click", OpenConfirmDialogExpr(p.ModalId))),
		If(p.DisabledReason != "", Disabled()),
		Class(triggerClass+" inline-flex items-center gap-2 disabled:cursor-not-allowed disabled:opacity-40"),
		If(p.TriggerAriaLabel != "", Aria("label", p.TriggerAriaLabel)),
		If(p.Icon != nil, p.Icon),
		Text(p.Label),
		If(p.TrailingIcon != nil, p.TrailingIcon),
	)
	if p.DisabledReason != "" {
		return DisabledReasonTooltip(trigger, "", Text(p.DisabledReason))
	}
	return Div(trigger, ConfirmDialog(p))
}

func OpenConfirmDialogExpr(modalId string) string {
	actionsId := modalId + "ConfirmActions"
	return Fstr(
		"ui.resetArrowList({{actionsId}}, {activeClass: 'ring-2', activateFirst: true}); {{modalId}}.showModal()",
		map[string]string{
			"actionsId": fmt.Sprintf("%q", actionsId),
			"modalId":   modalId,
		},
	)
}

func ConfirmDialog(p ConfirmButtonProps) Node {
	if p.ConfirmLabel == "" {
		p.ConfirmLabel = "Confirm"
	}
	confirmClass := PrimaryActionBtn
	if p.Destructive {
		confirmClass = DangerActionBtn
	}
	closeExpr := fmt.Sprintf("%s.close()", p.ModalId)
	confirmExpr := fmt.Sprintf("%s; %s", p.Action, closeExpr)
	// A write that sends ui.actionHeaders (every generated action does) leaves the dialog open until it commits:
	// the server closes it then (data-success-close), and a refused one stays under its error toast. Pending while in
	// flight, so it can't be sent twice. Anything else closes as it fires, as before.
	confirmId := p.ModalId + "ConfirmButton"
	pending := "_confirm" + ds.SafeNamespace(p.ModalId) + "Pending"
	serverCloses := SendsActionHeaders(p.Action)
	if serverCloses {
		confirmExpr = fmt.Sprintf("if ($%s) return; %s", pending, p.Action)
	}
	actionsId := p.ModalId + "ConfirmActions"
	keydownExpr := fmt.Sprintf(`
		if (evt.key === 'Escape') {
			evt.preventDefault()
			%s
		}
	`, closeExpr)

	return ModalDialog(
		p.ModalId, false,
		Div(
			Class("flex w-full max-w-md flex-col bg-surface shadow-md"),
			Data("on:keydown", keydownExpr),
			If(p.TestId != "", Data("testid", p.TestId)),

			// Header
			Div(
				Class("px-5 pb-4 pt-5"),
				Div(
					Class("flex items-baseline justify-between gap-3"),
					Div(
						Class("flex items-center gap-2"),
						If(p.Destructive, Span(
							Class("shrink-0 text-danger"),
							lucide.TriangleAlert(Class("w-4 h-4")),
						)),
						Span(
							Class("text-lg font-semibold text-fg tracking-tight"),
							p.Header,
						),
					),
					Span(
						Class("font-sans text-xs uppercase tracking-widest text-subtle"),
						Text(p.MonoHeader),
					),
				),
				If(p.Subtitle != "", P(
					Class("text-sm text-muted mt-1"),
					Text(p.Subtitle),
				)),
				If(p.Body != nil, Div(Class("mt-3"), p.Body)),
			),

			// Status bar footer — mirrors FormModal
			Div(
				Class("flex items-center justify-end bg-bg px-5 py-2.5"),
				Div(
					ID(actionsId),
					Attr("data-arrow-list-root"),
					Data("preserve-attr", "data-arrow-active-class"),
					Data("init", Fstr(
						`ui.initArrowList({{actionsId}}, {{actionsId}}, {
							activeClass: 'ring-2',
							previousKeys: ['ArrowLeft'],
							nextKeys: ['ArrowRight'],
							focusActive: true
						})`,
						map[string]string{"actionsId": fmt.Sprintf("%q", actionsId)},
					)),
					Class("flex flex-wrap items-center justify-end gap-2"),
					Button(
						Type("button"),
						AutoFocus(),
						Attr("data-arrow-item"),
						Attr("data-arrow-active"),
						Class(ModalActionBtn+" ring-2"),
						If(p.TestId != "", Data("testid", p.TestId+"Cancel")),
						Data("on:click", closeExpr),
						Text(cmp.Or(p.DismissLabel, "Cancel")),
					),
					Map(p.ExtraActions, func(extra ConfirmDialogAction) Node {
						class := ModalActionBtn
						if extra.Destructive {
							class = DangerActionBtn + " " + ModalButtonSizing
						}
						return Button(
							Type("button"),
							Attr("data-arrow-item"),
							Class(class),
							If(extra.TestId != "", Data("testid", extra.TestId)),
							Data("on:click", fmt.Sprintf("%s; %s", extra.Action, closeExpr)),
							Text(extra.Label),
						)
					}),
					If(p.SecondaryLabel != "", Button(
						Type("button"),
						Attr("data-arrow-item"),
						Class(ModalActionBtn),
						If(p.TestId != "", Data("testid", p.TestId+"Secondary")),
						Data("on:click", fmt.Sprintf("%s; %s", p.SecondaryAction, closeExpr)),
						Text(p.SecondaryLabel),
					)),
					Button(
						Type("button"),
						Attr("data-arrow-item"),
						Class(confirmClass+" "+ModalButtonSizing+" disabled:cursor-wait disabled:opacity-60"),
						If(p.TestId != "", Data("testid", p.TestId+"Confirm")),
						If(serverCloses, Group{ID(confirmId), Data("success-close", ""), Data("indicator", pending), Data("attr:disabled", "$"+pending)}),
						Data("on:click", confirmExpr),
						If(p.Destructive, lucide.TriangleAlert(Class("w-3.5 h-3.5"))),
						Text(p.ConfirmLabel),
					),
				),
			),
		),
	)
}
