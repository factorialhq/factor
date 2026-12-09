package ui

import (
	"fmt"
	"time"

	lucide "github.com/eduardolat/gomponents-lucide"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

type ToastType string

const (
	ErrorToast   ToastType = "error"
	SuccessToast ToastType = "success"
	WarningToast ToastType = "warning"
	InfoToast    ToastType = "info"
)

func ToastPlaceholders() Node {
	// this is where toast responses append too
	// if we drive toasts entirely from frontend state
	// navigating to a new page will flash the toast sometimes
	return Div(
		Div(ID("toast-container")),
	)
}

func Toast(toast_type ToastType, msg string) Node {
	toast_t := string(toast_type)

	// This seems like a lot of strings, normally I would string format in the word 'danger'
	// but then tailwind build tool doesn't pick it up so the style doesnt get applied at runtime.
	// tailwind requires the full string to be present somewhere for it to genreate the class

	border_color := "border-danger-border"
	bg_color := "bg-danger-soft"
	icon_color := "text-danger-500"
	text_color := "text-danger-soft-fg"
	text := "Error"
	// css_var := "--danger"
	switch toast_type {
	case SuccessToast:
		border_color = "border-success-border"
		bg_color = "bg-success-soft"
		icon_color = "text-success"
		text_color = "text-success-soft-fg"
		text = "Success"
		// css_var = "--success"
	case WarningToast:
		border_color = "border-warning-border"
		bg_color = "bg-warning-soft"
		icon_color = "text-warning"
		text_color = "text-warning-soft-fg"
		// css_var = "--warning"
		text = "Warning"
	case InfoToast: // TODO info colors
		border_color = "border-warning-border"
		bg_color = "bg-warning-soft"
		icon_color = "text-warning"
		text_color = "text-warning-soft-fg"
		// css_var = "--warning"
		text = "Warning"
	}
	return Div(
		ID(fmt.Sprintf("%s-toast-%d", toast_t, time.Now().UnixNano())),
		Class("fixed inset-x-0 mx-4 top-4 z-[9999]"),
		Data("toast", ""),
		Data("init__delay.5s", "el.remove()"),
		Div(
			Role("alert"),
			Class(fmt.Sprintf(`rounded-md border %s %s p-4 shadow-sm`, border_color, bg_color)),
			Div(
				Class("flex items-start gap-4"),
				lucide.CircleAlert(Class(fmt.Sprintf("-mt-0.5 size-6 %s", icon_color))),
				Div(
					Class("flex-1"),
					Strong(
						Class(fmt.Sprintf("block leading-tight font-medium %s", text_color)),
						Text(text),
					),
					P(
						Class(fmt.Sprintf("mt-0.5 text-sm %s", text_color)),
						Text(msg),
					),
				),
				Button(
					Type("button"),
					Aria("label", "Dismiss notification"),
					Data("on:click", "evt.currentTarget.closest('[data-toast]').remove()"),
					Class(IconBtnClass+" !size-8 !border-transparent !bg-transparent !shadow-none"),
					lucide.X(),
				),
			),
			// feedback from kate was this makes it look like its still loading, i kinda agree
			// Div(
			// 	// vibed loading line animation
			// 	Style(fmt.Sprintf("position:absolute;left:0;right:0;bottom:0;height:4px;background:var(%s);transform-origin:left;animation:shrink 5s linear forwards;", css_var)),
			// ),
		),
	)
}
