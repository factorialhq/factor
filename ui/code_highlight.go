package ui

import (
	"regexp"

	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// pythonTokenRe matches one Python/Starlark token per alternative, in priority order.
// Unterminated strings run to the end of the line (or text, for triple quotes).
var pythonTokenRe = regexp.MustCompile(`(#[^\n]*)` +
	`|((?i:[rbuf]{0,2})(?s:"""(?:\\.|[^\\])*?(?:"""|$)|'''(?:\\.|[^\\])*?(?:'''|$))` +
	`|(?i:[rbuf]{0,2})(?:"(?:\\.|[^"\\\n])*"?|'(?:\\.|[^'\\\n])*'?))` +
	`|(@[A-Za-z_][\w.]*)` +
	`|(\b(?:0[xXoObB][0-9a-fA-F_]+|\d[\d_]*\.?[\d_]*(?:[eE][+-]?\d+)?))` +
	`|([A-Za-z_]\w*)`)

var pythonKeywords = map[string]bool{
	"False": true, "None": true, "True": true, "and": true, "as": true, "assert": true,
	"async": true, "await": true, "break": true, "class": true, "continue": true, "def": true,
	"del": true, "elif": true, "else": true, "except": true, "finally": true, "for": true,
	"from": true, "global": true, "if": true, "import": true, "in": true, "is": true,
	"lambda": true, "load": true, "nonlocal": true, "not": true, "or": true, "pass": true,
	"raise": true, "return": true, "try": true, "while": true, "with": true, "yield": true,
}

// Class per capture group of pythonTokenRe; identifiers only get keywordCls.
var pythonTokenCls = []string{"text-subtle italic", "text-link", "text-muted", "text-link", ""}

const pythonKeywordCls = "font-semibold text-accent"

// PythonCode renders source as a <code> element with regex-based syntax highlighting.
func PythonCode(src string) Node {
	var nodes Group
	last := 0
	for _, m := range pythonTokenRe.FindAllStringSubmatchIndex(src, -1) {
		if m[0] > last {
			nodes = append(nodes, Text(src[last:m[0]]))
		}
		tok := src[m[0]:m[1]]
		cls := ""
		for g, c := range pythonTokenCls {
			if m[2*(g+1)] >= 0 {
				cls = c
				break
			}
		}
		if cls == "" && pythonKeywords[tok] {
			cls = pythonKeywordCls
		}
		if cls == "" {
			nodes = append(nodes, Text(tok))
		} else {
			nodes = append(nodes, Span(Class(cls), Text(tok)))
		}
		last = m[1]
	}
	if last < len(src) {
		nodes = append(nodes, Text(src[last:]))
	}
	return Code(nodes)
}
