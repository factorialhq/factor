package ui

import (
	"fmt"
	"github.com/factorialhq/factor/ds"

	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// a form modal's test ids: its form and its submit button
type FormModalTestIDs struct {
	Form   string
	Submit string
}

type FormModalProps struct {
	ModalId    string
	TestIDs    FormModalTestIDs
	Header     string
	MonoHeader string
	Subtitle   string
	PostRoute  string
	FormNodes  []Node
	SubmitText string
	MonoFooter string
}

func FormModal(props FormModalProps) Node {
	test_ids := props.TestIDs
	form_id := props.ModalId + "Form"

	// The server closes the dialog once the write commits (the create-form header ui.actionHeaders sends, see web.Headers), and
	// closing it clears the form. A failed write leaves both, so its error toast shows over what was typed. Pending
	// while the post is in flight, so the submit can't send twice.
	pending := "_formModal" + ds.SafeNamespace(props.ModalId) + "Pending"
	submit := fmt.Sprintf("evt.preventDefault(); if ($%s) return; const p = ui.formToJson(el); @post(%q, {payload:[p], headers:ui.actionHeaders(el,{})})", pending, props.PostRoute)
	return ModalFrame(ModalFrameProps{
		ModalId:             props.ModalId,
		ResetFormIdsOnClose: []string{form_id},
		Title:               Text(props.Header),
		MonoHeader:          props.MonoHeader,
		Subtitle:            props.Subtitle,
		Body: []Node{
			Form(
				ID(form_id),
				Data("testid", test_ids.Form),
				Class("flex flex-col"),
				Data("create-form", ""),
				Data("indicator", pending),
				Data("on:submit", submit),
				Map(props.FormNodes, func(n Node) Node {
					return Div(Class("p-3"), n)
				}),
			),
		},
		FooterLabel: props.MonoFooter,
		FooterActions: []Node{
			ModalCancelButton(props.ModalId),
			Button(
				Data("testid", test_ids.Submit),
				Type("submit"),
				Attr("form", form_id),
				Class(ModalPrimaryActionBtn+" disabled:cursor-wait disabled:opacity-60"),
				Data("attr:disabled", "$"+pending),
				Span(Data("text", fmt.Sprintf("$%s ? 'Saving…' : %s", pending, ds.Lit(props.SubmitText).JS())), Text(props.SubmitText)),
			),
		},
	})
}

func OpenFormModal(modal_id string, button_text string, icon Node) Node {
	return Button(
		Type("button"),
		Data("on:click", fmt.Sprintf("%s.showModal()", modal_id)),
		Class(PrimaryActionBtn),
		icon,
		Text(button_text),
	)
}

// OpenModalBtnUnless is an OpenModalBtn disabled while blocked, a client expression, saying why
func OpenModalBtnUnless(modal_id string, btn_class string, blocked string, reason string, nodes []Node) Node {
	if blocked == "" {
		return OpenModalBtn(modal_id, btn_class, nodes)
	}
	nodes = append(nodes, Data("attr:disabled", blocked))
	return DisabledReasonTooltip(OpenModalBtn(modal_id, btn_class+" disabled:cursor-not-allowed disabled:opacity-40", nodes), blocked, Text(reason))
}

func OpenModalBtn(modal_id string, btn_class string, nodes []Node) Node {
	nodes = append(nodes, []Node{
		Type("button"),
		Data("on:click", fmt.Sprintf("%s.showModal()", modal_id)),
		Class(btn_class + " inline-flex items-center gap-2"),
	}...)
	return Button(nodes...)
}
