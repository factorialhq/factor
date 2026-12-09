package ui

import (
	"fmt"
	"regexp"
	"strings"
)

var placeholderRe = regexp.MustCompile(`\{\{([a-zA-Z0-9_]+)\}\}`)

/*
Fstr fills {{name}} placeholders in tmpl from values. A placeholder without a value panics: templates are written in
code, so a missing one is a bug, not input.

	Fstr("{{id}}.showModal()", map[string]string{"id": "confirm"}) // confirm.showModal()
*/
func Fstr(tmpl string, values map[string]string) string {
	return placeholderRe.ReplaceAllStringFunc(tmpl, func(match string) string {
		key := strings.TrimSuffix(strings.TrimPrefix(match, "{{"), "}}")

		val, ok := values[key]
		if !ok {
			panic(fmt.Sprintf("missing template value %q", key))
		}

		return val
	})
}
