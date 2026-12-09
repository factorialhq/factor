package ui

import (
	"cmp"

	lucide "github.com/eduardolat/gomponents-lucide"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// how many candidates a multi-select picker shows a page
const MultiSelectPickerPageSize = 8

type PickerInitialContentVariant int

const (
	PickerInitialVariantDropdown PickerInitialContentVariant = iota
	PickerInitialVariantNoStyle
	PickerInitialVariantMulti
)

type PickerInitialContentProps struct {
	Node                  Node
	Variant               PickerInitialContentVariant
	Autofocus             bool
	TestID                string
	InitialContainerClass string
	InitialContainerAttrs Group
}

type PickerDropdownDirection int

const ( // like which side relative to the InitialContent that the dropdown spawns from
	PickerDropdownDirectionLeft PickerDropdownDirection = iota
	PickerDropdownDirectionRight
)

type PickerDropdownWidth int

const (
	PickerDropdownWidthContent PickerDropdownWidth = iota
	PickerDropdownWidthRoot
)

type DropdownContentProps struct {
	Node        Node
	Direction   PickerDropdownDirection
	Width       PickerDropdownWidth
	IgnoreMorph bool // required when the content is managed by its own collection/search patches
	KeepOpen    bool
	// Defaults to max-h-96.
	MaxHeightClass string
}

type PickerOption struct {
	Value                string
	Label                string // this is what gets searched
	Display              Node
	OnClick              string
	IsSelected           Node
	DisableCursorPointer bool
	Attrs                Group
	Href                 string // when set, a trailing icon links here without toggling the option
	NoCheckbox           bool   // for action rows (like "create") that are not a selectable value
}

func (o PickerOption) Render() Node {
	display := o.Display
	if display == nil {
		display = Span(Text(o.Label))
	}
	add_cursor_pointer := ""
	if !o.DisableCursorPointer {
		add_cursor_pointer += " cursor-pointer"
	}
	return Span(
		o.Attrs,
		Attr("data-arrow-item"),
		Attr("data-value", o.Value),
		Class(pickerOptionStyles+add_cursor_pointer),
		Data("on:click__prevent__stop", o.OnClick+"\nif (el.closest('[popover]')?.dataset.pickerKeepOpen !== 'true') el.closest('[popover]')?.hidePopover()"),
		If(!o.NoCheckbox, StyledCheckbox(
			"pointer-events-none",
			Attr("tabindex", "-1"),
			Attr("aria-hidden", "true"),
			If(o.IsSelected != nil, o.IsSelected),
		)),
		Button(
			Type("button"),
			Class(pickerOptionButtonStyles+add_cursor_pointer),
			Span(display),
		),
		If(o.Href != "", A(
			Href(o.Href),
			Title("Open"),
			Aria("label", "Open "+o.Label),
			Attr("tabindex", "-1"),
			Data("testid", "pickerOptionOpen"),
			// stop the row's toggle; the link still navigates
			Data("on:click", "evt.stopPropagation()"),
			Class("shrink-0 rounded p-1 text-muted hover:bg-fill hover:text-fg"),
			lucide.ArrowUpRight(Class("size-3.5")),
		)),
	)
}

type PickerDropdownContentProps struct {
	Selected        []PickerOption
	Candidates      []PickerOption
	EmptyContent    Node
	CandidateBodyID string
	// Defaults to max-h-56, sized for popovers; roomier hosts like modals can pass their own.
	CandidateMaxHeightClass string
	// Multi-select page size, matching a collection-backed picker.s page size. Defaults to MultiSelectPickerPageSize.
	PageSize int
	// over the candidates, defaults to Options
	Heading           string
	CandidateTrailing Node //  for pagination
}

// In collection context used for RENDER_ROWS w/ append so needs to stay broken out
func PickerDropdownCandidateRows(props PickerDropdownContentProps) Group {
	if len(props.Candidates) == 0 && props.EmptyContent != nil {
		return Group{props.EmptyContent}
	}
	return Group(Map(props.Candidates, PickerOption.Render))
}

// In collection context used for RENDER_ROWS so needs to stay broken out.
// The body ID sits on the scroll box so appended pages and the trailing
// sentinel land inside it instead of below it.
func PickerDropdownCandidateBody(props PickerDropdownContentProps) Node {
	return Div(
		If(props.CandidateBodyID != "", ID(props.CandidateBodyID)),
		Class(cmp.Or(props.CandidateMaxHeightClass, "max-h-56")+" "+pickerOptionsBaseStyles),
		PickerDropdownCandidateRows(props),
		If(len(props.Candidates) == 0 && props.EmptyContent == nil, Div(
			Class("px-3 py-2 font-sans text-xs uppercase text-muted"),
			Text("No options found."),
		)),
		props.CandidateTrailing,
	)
}

func PickerDropdownContent(props PickerDropdownContentProps) Node {
	selected := Group(Map(props.Selected, PickerOption.Render))
	return Div(
		If(len(selected) > 0, Div(
			Div(Class("px-3 py-2 font-sans text-xs uppercase text-muted"), Text("Selected")),
			Div(Class(pickerOptionsStyles), selected),
		)),
		Div(Class("px-3 py-2 font-sans text-xs uppercase text-muted"), Text(cmp.Or(props.Heading, "Options"))),
		PickerDropdownCandidateBody(props),
	)
}

type PickerLayoutProps struct {
	ID                string
	TestID            string
	Disabled          bool
	OpenURL           string
	LabelInnerContent Node
	InitialContent    PickerInitialContentProps
	DropdownContent   DropdownContentProps
	RootAttrs         Node
	RootContent       Node
}

func (p PickerLayoutProps) DropdownContentID() string {
	return p.ID + "Popover"
}

func initialContentWrapper(popoverID string, props PickerInitialContentProps, disabled bool, content Node) Node {
	common := Group{
		Type("button"),
		Attr("popovertarget", popoverID),
		If(disabled, Disabled()),
		If(props.Autofocus, AutoFocus()),
		If(props.TestID != "", Data("testid", props.TestID)),
		props.InitialContainerAttrs,
	}
	switch props.Variant {
	case PickerInitialVariantDropdown:
		return Button(
			common,
			Class("picker-dropdown-trigger "+props.InitialContainerClass),
			Span(Class("min-w-0 flex-1 truncate pr-1 text-left text-fg"), content),
			lucide.ChevronDown(Class("size-4 shrink-0 text-muted")),
		)
	case PickerInitialVariantNoStyle:
		return Button(
			common,
			Class("cursor-pointer disabled:cursor-not-allowed disabled:opacity-50 "+props.InitialContainerClass),
			content,
		)
	case PickerInitialVariantMulti:
		return Button(
			common,
			Class("picker-multi-dropdown-trigger "+props.InitialContainerClass),
			Span(Class("flex min-w-0 flex-1 flex-wrap gap-1 pr-1 text-left text-fg"), content),
			lucide.ChevronDown(Class("mt-0.5 size-4 shrink-0 text-muted")),
		)
	default:
		panic("unknown PickerInitialContentVariant")
	}
}

func PickerLayout(props PickerLayoutProps) Node {
	if props.ID == "" {
		panic("PickerLayoutProps must have an ID")
	}
	initialContent := initialContentWrapper(
		props.DropdownContentID(),
		props.InitialContent,
		props.Disabled,
		props.InitialContent.Node,
	)
	if props.LabelInnerContent != nil {
		initialContent = Label(
			Class("picker-label-wrap"),
			Span(Class("picker-label"), props.LabelInnerContent),
			initialContent,
		)
	}
	return Div(
		ID(props.ID),
		props.RootAttrs,
		If(props.TestID != "", Data("testid", props.TestID)),
		Attr("data-arrow-list-root"),
		Class("relative"),
		props.RootContent,
		initialContent,
		Div(
			ID(props.DropdownContentID()),
			Attr("popover", "auto"),
			If(props.DropdownContent.KeepOpen, Attr("data-picker-keep-open", "true")),
			If(props.OpenURL != "", Data("picker-open-url", props.OpenURL)),
			Class(pickerDropdownStyles(
				props.DropdownContent.Direction,
				props.DropdownContent.Width,
			)),
			Div(
				If(props.DropdownContent.IgnoreMorph, Attr("data-ignore-morph")),
				Class(cmp.Or(props.DropdownContent.MaxHeightClass, "max-h-96")+" overflow-y-auto"),
				props.DropdownContent.Node,
			),
		),
	)
}

func pickerDropdownStyles(
	direction PickerDropdownDirection,
	width PickerDropdownWidth,
) string {
	styles := pickerDropdownBaseStyles
	switch width {
	case PickerDropdownWidthContent: // usual width (usually wider than the current picker's root width)
		styles += " picker-popover-content-width"
	case PickerDropdownWidthRoot: // same width as the picker root's width
		styles += " picker-popover-root-width"
	default:
		panic("unknown PickerDropdownWidth")
	}
	switch direction {
	case PickerDropdownDirectionLeft:
		styles += " picker-popover-left"
	case PickerDropdownDirectionRight:
		styles += " picker-popover-right"
	default:
		panic("unknown PickerDropdownDirection")
	}
	return styles
}

const pickerDropdownBaseStyles = "picker-popover"

const pickerOptionsStyles = "max-h-56 " + pickerOptionsBaseStyles

const pickerOptionsBaseStyles = `
overflow-auto
border
border-border
bg-bg
`

const pickerOptionStyles = `
flex
min-h-[34px]
items-center
gap-2
border-b
border-border
px-2
last:border-b-0
hover:bg-fill
`

const pickerOptionButtonStyles = `
flex-1
text-left
text-sm
leading-tight
text-fg
whitespace-normal
line-clamp-2
`
