package ui

import (
	"fmt"
	"strings"

	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

type ModalFrameProps struct {
	ModalId             string
	DefaultOpen         bool
	WidthClass          string
	Attrs               []Node
	ResetFormIdsOnClose []string
	OnCloseJS           string

	Title       Node
	MonoHeader  string
	Subtitle    string
	HeaderExtra []Node

	Body        []Node
	FooterLabel string
	// on the footer's left in place of FooterLabel, like an option the actions go with
	FooterStart   Node
	FooterActions []Node
}

func ModalFrame(p ModalFrameProps) Node {
	if p.WidthClass == "" {
		p.WidthClass = "w-full max-w-md"
	}

	attrs := append([]Node{
		Class("flex flex-col overflow-visible bg-surface shadow-md " + p.WidthClass),
	}, p.Attrs...)
	closeJS := strings.Join(compactJS(
		ModalResetFormsJS(p.ResetFormIdsOnClose...),
		p.OnCloseJS,
	), "; ")
	frameNodes := append(attrs, []Node{
		Div(
			Class("bg-bg px-3 py-2.5"),
			Div(
				Class("flex items-baseline justify-between gap-3"),
				Span(
					Class("text-sm font-semibold tracking-tight text-fg"),
					p.Title,
				),
				Span(
					Class("font-sans text-[10px] uppercase tracking-widest text-subtle"),
					Text(p.MonoHeader),
				),
			),
			If(p.Subtitle != "", P(
				Class("mt-1 text-xs text-muted"),
				Text(p.Subtitle),
			)),
		),
		Group(p.HeaderExtra),
		Group(p.Body),
		If(len(p.FooterActions) > 0 || p.FooterLabel != "" || p.FooterStart != nil, Div(
			Class("flex items-center justify-between gap-3 bg-bg px-3 py-2"),
			If(p.FooterStart != nil, p.FooterStart),
			If(p.FooterStart == nil, Span(Class("font-sans text-xs uppercase tracking-wider text-subtle"), Text(p.FooterLabel))),
			Div(Class("flex items-center gap-2"), Group(p.FooterActions)),
		)),
	}...)

	return Dialog(
		Class("overflow-visible bg-bg"),
		If(p.DefaultOpen, Attr("open")),
		ID(p.ModalId),
		Attr("closedby", "any"),
		Data("preserve-attr", "open"),
		If(closeJS != "", Data("on:close", closeJS)),
		Div(frameNodes...),
	)
}

func ModalResetFormsJS(formIds ...string) string {
	resets := make([]string, 0, len(formIds))
	for _, formId := range formIds {
		if formId == "" {
			continue
		}
		resets = append(resets, fmt.Sprintf("document.getElementById(%q)?.reset()", formId))
	}
	return strings.Join(resets, "; ")
}

func compactJS(parts ...string) []string {
	compacted := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		compacted = append(compacted, part)
	}
	return compacted
}

func CloseModalJS(modalId string) string {
	return fmt.Sprintf("%s.close()", modalId)
}

func CloseModal(modalId string) Node {
	return Data("on:click", CloseModalJS(modalId))
}

func ModalCancelButton(modalId string) Node {
	return Button(
		Type("button"),
		Class(ModalActionBtn),
		CloseModal(modalId),
		Text("Cancel"),
	)
}
