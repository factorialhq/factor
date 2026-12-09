package ui

import (
	"fmt"
	"strings"

	lucide "github.com/eduardolat/gomponents-lucide"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

type AccordionMenuItem struct {
	// id of the item's element, for the few a test or a patch has to find
	Id   string
	Name string
	Link string
	// a static label that also marks the item as not navigable yet
	Badge string
	// id of the count slot rendered after the name, and the signal expression that fills it. The count
	// lives in a signal, never in this struct, so a full page re-render cannot wipe it
	CountId   string
	CountExpr string
	// where the count stops, see CappedCountText; 0 shows it as it is
	CountCap int
	// leads a group's name, and a link's when it has one
	Icon Node
	// puts a link's icon in the gutter to its left, so its name lines up with the links that have none
	HangIcon bool
	// a short muted word after a link's name saying what kind of thing it opens
	Tag      string
	Children []AccordionMenuItem
	// a group that starts open until the viewer closes it. Groups otherwise start closed.
	DefaultOpen bool
}

// The count slot rendered after a menu item's name. It binds to a signal rather than carrying a number, so
// any re-render of the nav keeps whatever the browser already knows. Only a positive count shows a badge:
// zero has nothing to report, and so does the seed the nav starts from before its first fetch answers.
// Hidden in the markup too, so the badge appears when there is a number for it rather than flashing empty
// for the one frame before datastar evaluates the expression.
//
// Fenced off from morphs: a re-render carries the hidden markup, and morphing it in would hide a badge whose
// signal has not changed and so never shows it again.
//
// Counts from countCap on read "<countCap-1>+", for a server that stops counting there.
// A count as its badge reads: "20+" from a countCap of 21, the count itself under it or with no cap (0)
func CappedCountText(count_expr string, countCap int) string {
	if countCap <= 0 {
		return count_expr
	}
	return fmt.Sprintf("%[1]s >= %[2]d ? '%[3]d+' : %[1]s", count_expr, countCap, countCap-1)
}

func CountSlot(id string, count_expr string, countCap int) Node {
	if id == "" || count_expr == "" {
		return nil
	}
	return Span(ID(id),
		Attr("data-ignore-morph"),
		Class("inline-flex shrink-0 ml-auto"),
		Data("show", fmt.Sprintf("%s > 0", count_expr)),
		Style("display: none"),
		Span(
			Class("rounded bg-fill px-1.5 text-[10px] font-medium text-fg min-w-4 text-center"),
			Data("text", CappedCountText(count_expr, countCap)),
		),
	)
}

func menuIconClass(hang bool) string {
	if hang {
		// back by the icon's width and the gap after it
		return "-ml-4.5 inline-flex shrink-0 [&>svg]:size-3"
	}
	return "inline-flex shrink-0 [&>svg]:size-3"
}

func AccordionMenu(menuItems []AccordionMenuItem, linkAttributes ...Node) Node {
	return Div(
		Ul(Class("space-y-px"),
			Map(menuItems, func(m AccordionMenuItem) Node {
				name_snaked := strings.ReplaceAll(strings.ReplaceAll(strings.ToLower(m.Name), " ", "_"), "-", " ")
				link_snaked := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(
					strings.ToLower(m.Link),
					" ", "_"),
					"-", " "),
					"/", " ")
				itemKey := fmt.Sprintf("$factorial_nav_%s_%s", link_snaked, name_snaked)
				menuLabel := Span(
					Class("flex w-full items-center justify-between gap-1.5 whitespace-nowrap"),
					If(m.Icon != nil, Span(Class(menuIconClass(m.HangIcon)), m.Icon)),
					Span(
						Class("min-w-0 flex-1 truncate text-[11px]"),
						Text(m.Name),
					),
					CountSlot(m.CountId, m.CountExpr, m.CountCap),
					If(m.Tag != "", Span(Class("shrink-0 text-[9px] tracking-wide text-subtle"), Text(m.Tag))),
					If(
						m.Badge != "",
						Span(
							Class("inline-flex shrink-0 ml-auto"),
							Badge(WARNING, Text(m.Badge)),
						),
					),
				)
				_ = itemKey
				linkNodes := []Node{
					Href(fmt.Sprintf("%s", m.Link)),
					Class(`
                            block rounded
                            px-2 py-1
                            text-[11px] font-medium uppercase text-muted
                            no-underline
                            transition-colors
                            hover:bg-fill hover:text-fg
                            focus:outline-none focus:bg-fill focus:text-fg
                        `),
				}
				if m.Tag != "" {
					// the tag takes room from the name, which then truncates sooner
					linkNodes = append(linkNodes, Title(m.Name))
				}
				linkNodes = append(linkNodes, linkAttributes...)
				linkNodes = append(linkNodes, menuLabel)
				return Li(
					If(m.Id != "", ID(m.Id)),
					If(m.Children == nil && m.Badge == "", A(linkNodes...)),
					If(m.Children == nil && m.Badge != "", Span(
						Class(`
                            block rounded
                            px-2 py-1
                            text-[11px] font-medium uppercase tracking-wide text-subtle
                            cursor-not-allowed
                            opacity-60
                        `),
						Attr("aria-disabled", "true"),
						menuLabel,
					)),
					If(m.Children != nil,
						Details(
							Class("group pb-1"),
							// a group nobody has toggled yet has no signal, which reads as closed unless it defaults open
							If(!m.DefaultOpen, Data("init", fmt.Sprintf(`el.open = %s`, itemKey))),
							If(m.DefaultOpen, Data("init", fmt.Sprintf(`el.open = %s !== false`, itemKey))),
							Data("on:toggle", fmt.Sprintf(`%s = el.open`, itemKey)),
							Data("preserve-attr", "open"), // when this gets patched in, it resets the state of the HTML property 'open'
							// then since we listen on:toggle, that toggles the persisted one to false. so it stays closed after that reset.
							Summary(
								Class(`
                                    grid h-7 grid-cols-[1rem_minmax(0,1fr)_1rem] items-center gap-1.5
                                    rounded px-1.5
                                    font-sans font-semibold uppercase tracking-[0.08em] text-muted
                                    cursor-pointer
                                    transition-colors
                                    hover:bg-fill hover:text-fg
                                    marker:content-none [&::-webkit-details-marker]:hidden
                                `),
								Span(Class("inline-flex size-4 items-center justify-center text-subtle group-hover:text-muted [&>svg]:size-3.5"),
									If(m.Icon != nil, m.Icon),
								),
								Span(
									Class("flex min-w-0 items-center justify-between gap-2"),
									Span(Class("min-w-0 truncate text-[12px]"), Text(m.Name)),
									If(
										m.Badge != "",
										Span(
											Class("inline-flex shrink-0"),
											Badge(WARNING, Text(m.Badge)),
										),
									),
								),
								Span(
									Class("inline-flex size-4 items-center justify-center justify-self-end text-subtle transition-transform duration-200 group-open:rotate-90"),
									lucide.ChevronRight(Class("size-4")),
								),
							),
							Div(
								Class("ml-4 pl-1.5"),
								AccordionMenu(m.Children, linkAttributes...),
							),
						),
					),
				)
			}),
		),
	)
}
