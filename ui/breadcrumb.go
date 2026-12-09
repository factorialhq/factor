package ui

import (
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

type BreadcrumbItem struct {
	Label string
	Href  string
}

func Breadcrumb(items []BreadcrumbItem) Node {
	if len(items) == 0 {
		return nil
	}

	children := make(Group, 0, len(items)*2-1)
	for i, item := range items {
		if i > 0 {
			children = append(children, Span(Class("shrink-0 text-subtle"), Text("/")))
		}
		if item.Href == "" {
			children = append(children, Span(Class("truncate text-fg"), Aria("current", "page"), Text(item.Label)))
			continue
		}
		children = append(children, A(Href(item.Href), Class("truncate hover:text-fg transition-colors"), Text(item.Label)))
	}

	return Nav(
		Class("flex items-center gap-1.5 text-[10px] uppercase tracking-wide text-muted"),
		Aria("label", "Breadcrumb"),
		children,
	)
}
