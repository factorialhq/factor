package ui

import (
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

func ModalDialog(id string, is_default_open bool, children ...Node) Node {
	return Dialog(
		Class("overflow-visible bg-bg"),
		If(is_default_open, Attr("open")),
		ID(id),
		Attr("closedby", "any"),
		Data("preserve-attr", "open"),
		Group(children),
	)
}
