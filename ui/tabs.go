package ui

import (
	"fmt"

	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

const (
	tabClass         = "-mb-px inline-flex items-baseline gap-2 border-b-2 px-1 py-2 text-sm hover:no-underline"
	TabCountClass    = "font-mono text-xs tabular-nums"
	tabActiveClass   = tabClass + " border-fg font-semibold text-fg"
	tabInactiveClass = tabClass + " border-transparent text-muted hover:border-border hover:text-fg"
)

// Tab is one of a page's views, each its own route under the same header
type Tab struct {
	Key, Label, Href string
	// after the label, nil for none
	Count Node
	// shows the tab disabled with this reason on hover, unless it is the active one
	DisabledReason string
	// a disabled tab's is TestId + "-disabled"
	TestId string
}

// Tabs are underlined text tabs, the active one marked for the page
func Tabs(ariaLabel string, active string, tabs ...Tab) Node {
	return Nav(Aria("label", ariaLabel), Class("flex flex-wrap gap-x-5 border-b border-border"), Map(tabs, func(tab Tab) Node {
		testId := func(suffix string) Node { return If(tab.TestId != "", Data("testid", tab.TestId+suffix)) }
		if tab.DisabledReason != "" && tab.Key != active {
			return NiceTitleTooltip(Span(Role("link"), Aria("disabled", "true"), Class(tabClass+" cursor-not-allowed border-transparent text-muted opacity-50"), testId("-disabled"), Text(tab.Label)),
				Text(tab.DisabledReason), "", "w-64 whitespace-normal")
		}
		class := tabInactiveClass
		if tab.Key == active {
			class = tabActiveClass
		}
		return A(Href(tab.Href), Class(class), If(tab.Key == active, Aria("current", "page")), testId(""), Text(tab.Label), tab.Count)
	}))
}

// TabCount is a tab's count after its label
func TabCount(count int) Node {
	return Span(Class(TabCountClass), Text(fmt.Sprint(count)))
}
