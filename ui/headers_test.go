// package ui_test, so ui itself never imports web: web will import ui once the middleware moves there
package ui_test

import (
	"os"
	"reflect"
	"regexp"
	"testing"

	"github.com/factorialhq/factor/web"
)

// TestActionHeaderNames: each header name ui.actionHeaders builds (h("…") in ui.js) is one web.Headers names
func TestActionHeaderNames(t *testing.T) {
	t.Parallel()
	js, err := os.ReadFile("uiassets/ui.js")
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{}
	names := reflect.ValueOf(web.NewHeaders(""))
	for i := range names.NumField() {
		if name := names.Field(i).String(); name != "" {
			known[name] = true
		}
	}
	used := regexp.MustCompile(`\bh\("([^"]+)"\)`).FindAllStringSubmatch(string(js), -1)
	if len(used) == 0 {
		t.Fatal(`no h("…") header names in ui.js`)
	}
	for _, m := range used {
		if !known[m[1]] {
			t.Errorf("ui.js sends header %q, which web.Headers doesn't name", m[1])
		}
	}
}
