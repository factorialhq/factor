package ui

import (
	"github.com/factorialhq/factor/ds"
	"github.com/factorialhq/factor/ui/internal/uidefs"
	"github.com/factorialhq/factor/ui/internal/uisignals"

	lucide "github.com/eduardolat/gomponents-lucide"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

type IconDropdownMenuItem struct {
	Label       string
	Icon        Node
	Action      string
	Badge       string
	Destructive bool
	Disabled    bool
	// why a disabled item is unavailable, shown under its label
	DisabledReason string
	// the item for what the page already shows, like the open view in a list of views
	Current bool
	// CurrentWhen is a JS expression for Current that changes in the browser, like an option a signal holds
	CurrentWhen string
	// Description is a few words under the label saying what the item does
	Description string
	// starts a new group of items, set apart from the ones above
	Separator bool
}

type IconDropdownMenuProps struct {
	Namespace           string
	Label               string
	InitialContent      Node
	InitialContentClass string
	InitialContentAttrs []Node
	Items               []IconDropdownMenuItem
	Disabled            bool
	// AlignRight opens the menu leftward from the trigger's right edge, for triggers pinned to a container's
	// right edge where a rightward menu would run off screen
	AlignRight bool
}

const dropdownMenuItemClass = "flex min-h-8 w-full items-center gap-2 whitespace-nowrap px-2 text-left text-xs text-fg hover:bg-fill disabled:cursor-not-allowed disabled:opacity-50 disabled:hover:bg-transparent cursor-pointer"

// important, or the item's own text color wins
const dropdownMenuDestructiveItemClass = " !text-danger hover:!bg-danger-soft hover:!text-danger-soft-fg"

func IconDropdownMenu(props IconDropdownMenuProps) Node {
	s := uisignals.IconDropdownMenu_New(props.Namespace)
	menuOpenedEvent := "dropdown-menu-opened"
	rootId := props.Namespace + "DropdownMenu"
	initialContentId := props.Namespace + "DropdownMenuTrigger"
	openExpr := Fstr(
		`{{isOpen}}=!{{isOpen}}
		if({{isOpen}}) {
			ui.resetArrowList({{rootId}}, {activeClass: 'bg-fill'})
			window.dispatchEvent(new CustomEvent('{{event}}', {detail: {namespace: {{namespace}}}}))
		}`,
		map[string]string{
			"isOpen":    s.IsOpen.JS(),
			"event":     menuOpenedEvent,
			"namespace": ds.Lit(props.Namespace).JS(),
			"rootId":    ds.Lit(rootId).JS(),
		},
	)
	initialContentClass := IconBtnClass + " !size-8 !border-transparent !bg-transparent !shadow-none"
	if props.InitialContentClass != "" {
		initialContentClass = props.InitialContentClass
	}

	initialContentNodes := []Node{
		ID(initialContentId),
		Type("button"),
		If(props.Disabled, Disabled()),
		Class(initialContentClass),
		Aria("label", props.Label),
		Title(props.Label),
		Data("on:click__prevent__stop", openExpr),
	}
	initialContentNodes = append(initialContentNodes, props.InitialContentAttrs...)
	initialContentNodes = append(initialContentNodes, props.InitialContent)

	// a menu can list what the viewer made, like saved views, so it scrolls rather than run off the page
	menuClass := "absolute left-0 top-full z-[1000] mt-1 max-h-96 min-w-48 overflow-y-auto bg-surface py-0.5 shadow-md"
	if props.AlignRight {
		menuClass = "absolute right-0 top-full z-[1000] mt-1 max-h-96 min-w-48 overflow-y-auto bg-surface py-0.5 shadow-md"
	}

	return Div(
		ID(rootId),
		Class("relative"),
		Attr("data-arrow-list-root"),
		Data("arrow-list-focus-active", "true"),
		Data("signals", s.InitExpr(uidefs.IconDropdownMenu{IsOpen: false}).JS()),
		Data("on:keydown__window", Fstr("if(evt.key == 'Escape') { {{isOpen}} = false }", map[string]string{"isOpen": s.IsOpen.JS()})),
		Data("on:"+menuOpenedEvent+"__window", Fstr(
			"if(evt.detail.namespace !== {{namespace}}) {{isOpen}} = false",
			map[string]string{
				"isOpen":    s.IsOpen.JS(),
				"namespace": ds.Lit(props.Namespace).JS(),
			},
		)),
		Data("on:click__outside", s.IsOpen.JS()+"=false"),
		Button(initialContentNodes...),
		Div(
			Data("show", s.IsOpen.JS()),
			Class(menuClass),
			Map(props.Items, func(item IconDropdownMenuItem) Node {
				itemClass := dropdownMenuItemClass
				if item.Destructive {
					itemClass += dropdownMenuDestructiveItemClass
				}
				if item.Separator {
					itemClass += " mt-0.5 border-t border-border"
				}
				// a described item reads as a small block of its own
				if item.Description != "" {
					itemClass += " px-3 py-2"
				}
				return Button(
					Type("button"),
					Attr("data-arrow-item"),
					If(item.Disabled, Disabled()),
					If(item.Current, Aria("current", "true")),
					If(item.CurrentWhen != "", Data("attr:aria-current", item.CurrentWhen+" ? 'true' : false")),
					Class(itemClass),
					If(!item.Disabled, Data("on:click__prevent__stop", item.Action+"; "+s.IsOpen.JS()+"=false")),
					If(item.Icon != nil, item.Icon),
					Span(
						Class("min-w-0 max-w-72 flex-1 text-left"),
						// a label can be something the viewer named, like a saved view
						Span(Class("block truncate"), Text(item.Label)),
						If(item.Description != "", Span(Class("mt-0.5 block max-w-56 whitespace-normal text-[11px] leading-4 text-muted"), Text(item.Description))),
						If(item.Disabled && item.DisabledReason != "", Span(Class("block max-w-56 whitespace-normal pb-1 text-[11px] leading-4"), Text(item.DisabledReason))),
					),
					If(item.Badge != "", Badge(WARNING, Text(item.Badge))),
					If(item.Current, lucide.Check(Class("size-3.5 shrink-0 text-muted"))),
					If(item.CurrentWhen != "", lucide.Check(Class("size-3.5 shrink-0 text-muted"), Data("show", item.CurrentWhen), Style("display: none"))),
				)
			}),
		),
	)
}
