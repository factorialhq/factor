// some nice datastar patterns
package ui

import (
	"cmp"
	"strings"
	"unicode"

	lucide "github.com/eduardolat/gomponents-lucide"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

func UserInitials(email string, name string) string {
	displayName := strings.TrimSpace(name)
	words := strings.Fields(displayName)
	if len(words) == 0 {
		emailName, _, _ := strings.Cut(email, "@")
		words = strings.FieldsFunc(emailName, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsNumber(r)
		})
	}
	if len(words) == 0 {
		return "U"
	}

	first := []rune(words[0])
	initials := first[:1]
	if len(words) > 1 {
		last := []rune(words[len(words)-1])
		initials = append(initials, last[0])
	} else if len(first) > 1 {
		initials = append(initials, first[1])
	}
	return strings.ToUpper(string(initials))
}

func UserAvatar(email string, name string) Node {
	return userAvatar(email, name, "")
}

// A person's avatar as the page's own subject (Home's greeting), not one among many
func LargeUserAvatar(email string, name string) Node {
	return Span(
		Aria("hidden", "true"),
		Class("inline-flex size-14 shrink-0 items-center justify-center rounded-full font-sans text-lg font-semibold "+AvatarColor(email+name)),
		Text(UserInitials(email, name)),
	)
}

func ClickableUserAvatar(email string, name string) Node {
	content := Text(UserInitials(email, name))
	className := "relative inline-flex size-7 shrink-0 cursor-pointer items-center justify-center text-[10px] font-semibold"
	if email == "" && name == "" {
		content = lucide.UserPlus(Class("size-4"))
	} else {
		className = "clickable-avatar"
	}
	return Span(
		Title(email),
		Aria("label", email),
		Data("on:pointerdown__stop", "true"),
		Class(className),
		content,
	)
}

// ClickableUserAvatar followed by the user's name, or email when they have none, or "Unassigned", for user
// picker chips with room to spell out who it is; tight spots use ClickableUserAvatar alone
func UserPickerLabel(email string, name string) Node {
	label := cmp.Or(strings.TrimSpace(name), email)
	if label == "" {
		return Group{
			ClickableUserAvatar("", ""),
			Span(Class("min-w-0 truncate pr-1 text-sm text-muted"), Text("Unassigned")),
		}
	}
	return Group{
		ClickableUserAvatar(email, name),
		Span(Class("min-w-0 truncate pr-1 text-sm text-fg"), Text(label)),
	}
}

// the hover and focus bubble and its wrapper, styled in tailwind.css with no script, so they also work
// in markup a script writes with innerHTML, like the gantt rail
const niceTooltipBubbleClass = "nice-tooltip-bubble"

const niceTooltipWrapperClass = "nice-tooltip"

// A link in the tooltip stays reachable: the bubble waits a moment before hiding, so the pointer can
// cross to it.
func NiceTitleTooltip(trigger Node, tooltip Node, wrapperClass, tooltipClass string) Node {
	class := niceTooltipBubbleClass
	if tooltipClass != "" {
		class += " " + tooltipClass
	}
	return Span(
		Attr("tabindex", "0"),
		Class(strings.TrimSpace(niceTooltipWrapperClass+" "+wrapperClass)),
		trigger,
		Span(Class(class), tooltip),
	)
}

// Names what an icon button does on hover and keyboard focus. The button itself takes focus, so unlike
// NiceTitleTooltip the wrapper adds no tab stop. Give the button an aria-label and no title, or the browser shows
// its own tooltip too. wrapperClass sizes the wrapper, as for a button that fills a segmented control's height.
func IconTooltip(trigger Node, label string, wrapperClass ...string) Node {
	class := niceTooltipWrapperClass
	if len(wrapperClass) > 0 {
		class += " " + wrapperClass[0]
	}
	return Span(
		Class(class),
		trigger,
		Span(Class(niceTooltipBubbleClass+" whitespace-nowrap"), Text(label)),
	)
}

// ReasonButton is a button disabled with its reason, rather than hidden, when reason says it can't be used
func ReasonButton(reason string, nodes ...Node) Node {
	button := Button(If(reason != "", Disabled()), Group(nodes))
	if reason == "" {
		return button
	}
	return DisabledReasonTooltip(button, "", Text(reason))
}

// Says why a control the viewer can't use is unavailable. The wrapper carries the hover, which a disabled child
// would swallow, and tabindex keeps the reason reachable from the keyboard.
//
// show_expr is a datastar expression for a reason only the browser knows, like who the viewer is. Pass "" when the
// server already decided, and nothing when the control works, so the bubble never appears for viewers it works for.
func DisabledReasonTooltip(trigger Node, show_expr string, reason Node, wrapperClass ...string) Node {
	if reason == nil {
		return trigger
	}
	class := niceTooltipWrapperClass
	if len(wrapperClass) > 0 {
		class += " " + wrapperClass[0]
	}
	bubble := Span(
		Class(niceTooltipBubbleClass+" w-56 whitespace-normal text-left leading-4"),
		If(show_expr != "", Group{Data("show", show_expr), Style("display: none")}),
		reason,
	)
	return Span(
		// focusable, so a keyboard reaches the reason of a disabled trigger, but only while it shows, or
		// every enabled trigger costs an extra tab stop
		If(show_expr == "", Attr("tabindex", "0")),
		If(show_expr != "", Data("attr:tabindex", "("+show_expr+") ? '0' : false")),
		Class(class),
		trigger,
		bubble,
	)
}

// UnavailableActionBtn is an action the viewer can't use: shown, disabled, and saying why on hover, rather than
// hidden or failing after the click.
func UnavailableActionBtn(class string, reason string, content ...Node) Node {
	return DisabledReasonTooltip(Button(append([]Node{
		Type("button"), Disabled(),
		Class(class + " inline-flex items-center gap-2 disabled:cursor-not-allowed disabled:opacity-40"),
	}, content...)...), "", Text(reason))
}

func userAvatar(email string, name string, cursorClass string) Node {
	tooltip := name
	if tooltip == "" {
		tooltip = email
	}
	return NiceTitleTooltip(
		Span(
			Aria("label", email),
			Class("inline-flex size-7 shrink-0 items-center justify-center rounded-full border border-bg font-sans text-[9px] font-semibold hover:z-10 "+AvatarColor(email+name)+" "+cursorClass),
			Text(UserInitials(email, name)),
		),
		Text(tooltip),
		"",
		"whitespace-nowrap",
	)
}

// AvatarColor is the Tailwind classes for a person's avatar, the same for the same identity (an email and name)
func AvatarColor(identity string) string {
	avatarColors := []string{
		"bg-avatar-peach text-avatar-peach-fg",
		"bg-avatar-teal text-avatar-teal-fg",
		"bg-avatar-purple text-avatar-purple-fg",
	}
	index := 0
	for _, r := range identity {
		index += int(r)
	}
	return avatarColors[index%len(avatarColors)]
}
