// Package web holds what an app's HTTP handlers share: the request they take, the outputs they return and the writers
// that send them, and the names of the request headers a page sends with a write.
package web

// DefaultHeaderPrefix is the prefix an app uses unless it picks its own
const DefaultHeaderPrefix = "x-factorial-"

/*
Headers are the names of the request headers a write can carry, each the prefix then a fixed name. ui.actionHeaders
(pkg/ui) sends most of them, built from the prefix ui.HeadAssetsProps.HeaderPrefix renders, so the two must match.
*/
type Headers struct {
	// what every name below starts with, e.g. DefaultHeaderPrefix
	Prefix string
	// after the write, re-render only the element with this id, from RefreshScopeURL
	RefreshScopeID   string
	RefreshScopeURL  string
	RefreshScopeOnly string
	// validate the write, then roll it back
	DryRun string
	// where the browser goes once the write commits. A failed write ignores it, so its error toast stays on the page
	// it was made from.
	SuccessRedirect string
	// the form whose dialog closes once the write commits
	CreateForm string
	// the form that gets a write-success event once the write commits
	NotifyForm string
	// "true": a failed write skips the page refresh, so the form keeps what was typed
	KeepInput string
}

// NewHeaders names each header with prefix
func NewHeaders(prefix string) Headers {
	return Headers{
		Prefix:           prefix,
		RefreshScopeID:   prefix + "refresh-scope-id",
		RefreshScopeURL:  prefix + "refresh-scope-url",
		RefreshScopeOnly: prefix + "refresh-scope-only",
		DryRun:           prefix + "dry-run",
		SuccessRedirect:  prefix + "success-redirect",
		CreateForm:       prefix + "create-form",
		NotifyForm:       prefix + "notify-form",
		KeepInput:        prefix + "keep-input",
	}
}
