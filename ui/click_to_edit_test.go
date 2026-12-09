package ui

import (
	"strings"
	"testing"
)

func TestClickToEditAreaClampsDisplayedText(t *testing.T) {
	t.Parallel()

	var rendered strings.Builder
	err := ClickToEditArea{
		Text:        "line one\nline two",
		TextClass:   "text-sm text-muted",
		Placeholder: "No description.",
		Id:          "descriptionClamp",
		MaxLength:   5000,
	}.Build().Render(&rendered)
	equal(t, nil, err)

	html := rendered.String()
	// Display mode is capped to a max height with a truncation ellipsis, and the
	// clamp is toggleable without entering edit mode.
	contains(t, html, `class="text-sm text-muted whitespace-pre-wrap"`)
	contains(t, html, `line-clamp-6`)
	// Edit mode still shows the full text, unclamped.
	contains(t, html, `<textarea id="_descriptionClamp_Input"`)
	contains(t, html, `class="text-sm text-muted field-sizing-content min-h-24 max-h-[60vh]`)
	contains(t, html, `maxlength="5000"`)
	// Live-page morphs must not clobber an in-progress edit.
	contains(t, html, `data-signals__ifmissing=`)
	contains(t, html, `<textarea id="_descriptionClamp_Input" data-ignore-morph`)
	// The edit affordance is keyboard reachable.
	contains(t, html, `<button type="button" title="Edit"`)
}

func TestClickToEditSingleLineIsNotClamped(t *testing.T) {
	t.Parallel()

	var rendered strings.Builder
	err := ClickToEdit{
		Text:      "a title",
		TextClass: "text-sm text-muted",
		Id:        "titleNoClamp",
	}.Build().Render(&rendered)
	equal(t, nil, err)

	notContains(t, rendered.String(), "line-clamp")
	// Without a cap there is no length counter.
	notContains(t, rendered.String(), "limit reached")
}

func TestClickToEditShowsLengthCounterWhenCapped(t *testing.T) {
	t.Parallel()

	var rendered strings.Builder
	err := ClickToEdit{
		Text:      "a title",
		Id:        "titleCounter",
		MaxLength: 200,
	}.Build().Render(&rendered)
	equal(t, nil, err)

	html := rendered.String()
	contains(t, html, `maxlength="200"`)
	// maxlength silently drops extra typing, so the counter shows the cap and
	// turns red once it is reached.
	contains(t, html, `&#39;/200 · limit reached&#39;`)
	contains(t, html, `&#39;text-danger&#39;: ($_titleCounter_draftValue || &#39;&#39;).length &gt;= 200`)
}

// Datastar rewrites `@name(` into an action call even inside string literals, so user text pasted into a title
// (like a stack trace) must reach Datastar expressions with the @ escaped, or the page never initialises.
func TestClickToEditEscapesActionSyntaxInText(t *testing.T) {
	t.Parallel()

	text := `trace: await @patch('/work-orders', {payload: {id:"x"}}) C:\`
	var rendered strings.Builder
	err := ClickToEdit{Text: text, Id: "titleTrace"}.Build().Render(&rendered)
	equal(t, nil, err)

	html := rendered.String()
	// Only the display text keeps the literal; the signals and the edit button carry the escaped form.
	equal(t, 1, strings.Count(html, "@patch("))
	contains(t, html, `\u0040patch(`)
	contains(t, html, `C:\u005c&#34;`)
}
