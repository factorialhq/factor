package ui

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/factorialhq/factor/ds"
	"github.com/google/uuid"
	. "maragu.dev/gomponents"
)

func render(t *testing.T, n Node) string {
	t.Helper()
	var b strings.Builder
	if err := n.Render(&b); err != nil {
		t.Fatalf("render: %v", err)
	}
	return b.String()
}

func contains(t *testing.T, html string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q in\n%s", want, html)
		}
	}
}

func TestAccordionMenu(t *testing.T) {
	t.Parallel()
	html := render(t, AccordionMenu([]AccordionMenuItem{
		{Name: "P1", Link: "P2", Children: []AccordionMenuItem{{Name: "C1", Link: "C1", Children: []AccordionMenuItem{{Name: "GC1", Link: "GC1"}}}}},
		{Name: "With badge", Badge: "Coming", Children: []AccordionMenuItem{{Name: "Preview"}}},
		{Name: "Inbox", Link: "/inbox", CountId: "inboxCount", CountExpr: "$inbox", CountCap: 21},
	}))
	contains(t, html, "C1", "GC1", "With badge", "Coming", "Preview", `id="inboxCount"`, "$inbox &gt;= 21 ? &#39;20+&#39; : $inbox")
}

func TestCappedCountText(t *testing.T) {
	t.Parallel()
	if got := CappedCountText("$n", 0); got != "$n" {
		t.Errorf("uncapped = %q", got)
	}
	if got := CappedCountText("$n", 21); got != "$n >= 21 ? '20+' : $n" {
		t.Errorf("capped = %q", got)
	}
}

// modals, toasts and buttons
func TestDialogs(t *testing.T) {
	t.Parallel()
	html := render(t, ConfirmButton(ConfirmButtonProps{ModalId: "deleteWidget", Label: "Delete", Action: "@delete('/widgets/1')", Destructive: true, TestId: "delete"}))
	contains(t, html, `id="deleteWidget"`, "Delete", "@delete(&#39;/widgets/1&#39;); deleteWidget.close()", "ui.initArrowList(", `data-testid="deleteConfirm"`)

	// one sending ui.actionHeaders waits for the server to close it, pending so it can't be sent twice
	action := "@post('/widgets', {headers: ui.actionHeaders(el, {})})"
	if !SendsActionHeaders(action) {
		t.Fatalf("SendsActionHeaders(%q) = false", action)
	}
	html = render(t, ConfirmDialog(ConfirmButtonProps{ModalId: "post", Action: action}))
	contains(t, html, "if ($_confirm_post_Pending) return;")

	html = render(t, FormModal(FormModalProps{ModalId: "newWidget", TestIDs: FormModalTestIDs{Form: "widgetForm", Submit: "widgetSubmit"}, Header: "New widget", PostRoute: "/widgets", SubmitText: "Create"}))
	contains(t, html, `id="newWidget"`, `data-testid="widgetForm"`, `data-testid="widgetSubmit"`, "ui.formToJson(el)", "ui.actionHeaders(el,{})", "New widget", "Create")

	contains(t, render(t, ModalDialog("plain", true, Text("body"))), "<dialog", `id="plain"`, "body")

	for _, kind := range []ToastType{ErrorToast, SuccessToast, WarningToast, InfoToast} {
		contains(t, render(t, Toast(kind, "Saved <b>")), "Saved &lt;b&gt;")
	}
}

// pickers
func TestFixedListPicker(t *testing.T) {
	t.Parallel()
	html := render(t, FixedListPickerClientSide(FixedListPickerClientSideProps[string]{
		ID:       "color",
		TestIDs:  PickerTestIDs{Picker: "colorPicker", PickerButton: "colorButton", PickerOption: "colorOption"},
		Label:    "Color",
		Selected: ds.Signal[string]{Path: "_color"},
		Options: []FixedListPickerOption[string]{
			{Value: "red", Label: "Red"},
			{Value: "blue", Label: "Blue"},
		},
	}))
	contains(t, html, "Color", "Red", "Blue", `data-testid="colorPicker"`, `data-testid="colorButton"`, "data-arrow-list-root")

	contains(t, render(t, MultiSelectPopover(MultiSelectPopoverProps{ID: "tags", ButtonFallback: "All tags"})), `id="tags`, "All tags")
}

// navigation and display
func TestNavigationAndDisplay(t *testing.T) {
	t.Parallel()
	html := render(t, Tabs("Views", "One",
		Tab{Key: "One", Label: "One", Href: "/one"},
		Tab{Key: "Two", Label: "Two", Href: "/two", DisabledReason: "Not yet", TestId: "two"}))
	contains(t, html, `aria-label="Views"`, `href="/one"`, "Not yet", `data-testid="two-disabled"`)

	contains(t, render(t, Badge(WARNING, Text("Late"))), "Late")
	contains(t, render(t, Breadcrumb([]BreadcrumbItem{{Label: "Home", Href: "/"}, {Label: "Widgets"}})), "Home", "Widgets")
	contains(t, render(t, Backlink("Back", "/widgets")), `href="/widgets"`, "Back")
	contains(t, render(t, NiceTitleTooltip(Text("trigger"), Text("tip"), "", "")), "nice-tooltip", "trigger", "tip")
	contains(t, render(t, UserAvatar("ada@example.com", "Ada Lovelace")), "AL", AvatarColor("ada@example.comAda Lovelace"))
	if AvatarColor("x") != AvatarColor("x") {
		t.Error("AvatarColor isn't stable")
	}
	if color := PresenceColor(uuid.New()); !strings.HasPrefix(color, "var(--presence-") {
		t.Errorf("PresenceColor = %q", color)
	}
	contains(t, render(t, PythonCode("def f(): return 1")), "def")
}

// inputs
func TestInputs(t *testing.T) {
	t.Parallel()
	contains(t, render(t, StyledInput("part_number", "part_number")), `id="part_number"`, `name="part_number"`, "Part Number")
	contains(t, render(t, StyledCheckbox("")), `type="checkbox"`)
	contains(t, render(t, ToggleSwitch(ToggleSwitchProps{ID: "notify", Label: "Notify me", Checked: true, OnChange: "@post('/notify')"})), `id="notify"`, "Notify me")
}

func TestLayeredGraph(t *testing.T) {
	t.Parallel()
	layout := LayoutLayeredGraph(3, []LayeredGraphEdge{{Parent: 0, Child: 1}, {Parent: 1, Child: 2}}, 100, 40, LayeredGraphDown)
	if len(layout.X) != 3 || layout.Y[0] == layout.Y[2] {
		t.Fatalf("a chain of 3 should take 3 layers: %+v", layout)
	}
	html := render(t, LayeredGraph(LayeredGraphProps{Cards: []Node{Text("A"), Text("B")}, Edges: []LayeredGraphEdge{{Parent: 0, Child: 1, Label: "x2"}}, CardWidth: 100, CardHeight: 40}))
	contains(t, html, "A", "B", "x2")

	defer func() {
		if recover() == nil {
			t.Error("a cycle should panic")
		}
	}()
	LayoutLayeredGraph(2, []LayeredGraphEdge{{Parent: 0, Child: 1}, {Parent: 1, Child: 0}}, 100, 40, LayeredGraphDown)
}

func TestFstr(t *testing.T) {
	t.Parallel()
	if got := Fstr("{{a}}-{{b}}", map[string]string{"a": "1", "b": "2"}); got != "1-2" {
		t.Errorf("Fstr = %q", got)
	}
	defer func() {
		if recover() == nil {
			t.Error("a missing value should panic")
		}
	}()
	Fstr("{{missing}}", nil)
}

func TestAssets(t *testing.T) {
	t.Parallel()
	html := render(t, HeadAssets(HeadAssetsProps{PresenceURL: "/live/presence", HeaderPrefix: "x-app-"}))
	contains(t, html, Assets.URL("/uiassets/theme.css"), Assets.URL("/uiassets/ui.js"), Assets.URL("/uiassets/presence.js"), `data-presence-url="/live/presence"`, `data-header-prefix="x-app-"`)

	for _, path := range []string{"/uiassets/ui.js", "/uiassets/presence.js", "/uiassets/theme.css"} {
		res := httptest.NewRecorder()
		Assets.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, Assets.URL(path), nil))
		body, _ := io.ReadAll(res.Body)
		if res.Code != http.StatusOK || len(body) == 0 {
			t.Errorf("GET %s = %d, %d bytes", path, res.Code, len(body))
		}
	}
}

// every ui.<name>( the components render is a function ui.js defines
func TestUIJSDefinesWhatComponentsCall(t *testing.T) {
	t.Parallel()
	js, err := os.ReadFile(filepath.Join("uiassets", "ui.js"))
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	call := regexp.MustCompile(`\bui\.([a-z]\w*)\(`)
	calls := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range call.FindAllStringSubmatch(string(src), -1) {
			calls++
			if !regexp.MustCompile(`(?m)^  ` + m[1] + `\(`).Match(js) {
				t.Errorf("%s calls ui.%s, which ui.js doesn't define", file, m[1])
			}
		}
	}
	if calls == 0 {
		t.Error("found no ui.<name>( calls; did the namespace change?")
	}
}
