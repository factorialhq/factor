package ui

import (
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

func DiamondIcon(colorCls string) Node {
	if colorCls == "" {
		colorCls = "bg-accent"
	}
	return Div(
		Class(
			colorCls +
				" inline-block h-2 w-2 rotate-45 relative -top-1",
		),
	)
}
