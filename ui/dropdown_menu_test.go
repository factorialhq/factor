package ui

import (
	"strings"
	"testing"

	. "maragu.dev/gomponents"
)

func renderIconDropdownMenu(t *testing.T, align_right bool) string {
	t.Helper()
	var rendered strings.Builder
	err := IconDropdownMenu(IconDropdownMenuProps{
		Namespace:      "_dropdownAlign",
		Label:          "Actions",
		InitialContent: Text("..."),
		AlignRight:     align_right,
		Items:          []IconDropdownMenuItem{{Label: "Do it", Action: "void 0"}},
	}).Render(&rendered)
	equal(t, nil, err)
	return rendered.String()
}

// A trigger pinned to a container's right edge opens its menu leftward, so the menu stays on screen.
func TestIconDropdownMenuAlignRightOpensLeftward(t *testing.T) {
	t.Parallel()

	html := renderIconDropdownMenu(t, false)
	contains(t, html, `class="absolute left-0 top-full`)
	notContains(t, html, `right-0`)

	html = renderIconDropdownMenu(t, true)
	contains(t, html, `class="absolute right-0 top-full`)
	notContains(t, html, `left-0`)
}

func notContains(t *testing.T, html string, unwanted ...string) {
	t.Helper()
	for _, u := range unwanted {
		if strings.Contains(html, u) {
			t.Errorf("unexpected %q in\n%s", u, html)
		}
	}
}

func equal[T comparable](t *testing.T, want, got T) {
	t.Helper()
	if want != got {
		t.Fatalf("want %v, got %v", want, got)
	}
}
