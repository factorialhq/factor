package collection

import (
	"strings"

	"github.com/factorialhq/factor/ds"
	"github.com/factorialhq/factor/ui/internal/uidefs"
	"github.com/factorialhq/factor/ui/internal/uisignals"
)

// CollectionSignals is a collection's row selection signals
type CollectionSignals = uisignals.CollectionSignals

// CollectionSignalsInput is CollectionSignals' values, for its InitExpr
type CollectionSignalsInput = uidefs.CollectionSignals

// CollectionSignals_New is the selection signals of the collection whose signals start with prefix
func CollectionSignals_New(prefix string) CollectionSignals {
	return uisignals.CollectionSignals_New(prefix)
}

// QuerySignalsInput is QuerySignals' values, for its InitExpr. Q is the app's query and F its filter
type QuerySignalsInput[Q, F any] struct {
	Query Q `json:"query"`
	// Filters
	NewFilter    F      `json:"newFilter"`
	AddingFilter bool   `json:"addingFilter"`
	FirstField   string `json:"firstField"`
	// Search
	DraftSearch string `json:"search"`
	// Pagination
	NextCursor string `json:"nextCursor"`
	// the URL params this collection's page reads, besides the universal ones, kept when a query re-renders it, see
	// shared.CollectionInput.PageParams
	PageParams []string `json:"pageParams"`
}

// QuerySignals is a collection's query control signals, all transient. Q and F are the app's query and filter types,
// QS and FS the typed signals of their fields, which Query and NewFilter return
type QuerySignals[Q, F, QS, FS any] struct {
	ds.Signal[QuerySignalsInput[Q, F]]
	AddingFilter ds.Signal[bool]     `json:"addingFilter"`
	FirstField   ds.Signal[string]   `json:"firstField"`
	DraftSearch  ds.Signal[string]   `json:"search"`
	NextCursor   ds.Signal[string]   `json:"nextCursor"`
	PageParams   ds.Signal[[]string] `json:"pageParams"`

	newQuery  func(path string) QS
	newFilter func(path string) FS
}

// QuerySignals_New is the query signals of the collection whose signals start with prefix. newQuery and newFilter
// make the typed signals of the query and the new filter from their paths
func QuerySignals_New[Q, F, QS, FS any](prefix string, newQuery func(path string) QS, newFilter func(path string) FS) QuerySignals[Q, F, QS, FS] {
	return QuerySignals[Q, F, QS, FS]{
		Signal:       ds.Signal[QuerySignalsInput[Q, F]]{Path: prefix},
		AddingFilter: ds.Signal[bool]{Path: addingFilterPath(prefix)},
		FirstField:   ds.Signal[string]{Path: firstFieldPath(prefix)},
		DraftSearch:  ds.Signal[string]{Path: transientPath(prefix + "search")},
		NextCursor:   ds.Signal[string]{Path: transientPath(prefix + "nextCursor")},
		PageParams:   ds.Signal[[]string]{Path: transientPath(prefix + "pageParams")},
		newQuery:     newQuery,
		newFilter:    newFilter,
	}
}

// Query is the query signal's typed fields
func (s QuerySignals[Q, F, QS, FS]) Query() QS {
	return s.newQuery(queryPath(s.Signal.Path))
}

// QuerySignal is the query signal itself, the one Query's fields belong to
func (s QuerySignals[Q, F, QS, FS]) QuerySignal() ds.Signal[Q] {
	return ds.Signal[Q]{Path: queryPath(s.Signal.Path)}
}

// NewFilter is the filter being edited's typed fields
func (s QuerySignals[Q, F, QS, FS]) NewFilter() FS {
	return s.newFilter(newFilterPath(s.Signal.Path))
}

// queryPath is the query signal's path in the collection whose signals start with prefix
func queryPath(prefix string) string {
	return transientPath(prefix + "query")
}

// newFilterPath is the edited filter signal's path in the collection whose signals start with prefix
func newFilterPath(prefix string) string {
	return transientPath(prefix + "newFilter")
}

// addingFilterPath is the adding filter signal's path in the collection whose signals start with prefix
func addingFilterPath(prefix string) string {
	return transientPath(prefix + "addingFilter")
}

// firstFieldPath is the first field signal's path in the collection whose signals start with prefix
func firstFieldPath(prefix string) string {
	return transientPath(prefix + "firstField")
}

// InitExpr initialises every query signal from input
func (s QuerySignals[Q, F, QS, FS]) InitExpr(input QuerySignalsInput[Q, F]) ds.Expr[QuerySignals[Q, F, QS, FS]] {
	return ds.Signals[QuerySignals[Q, F, QS, FS]](
		ds.Init(s.QuerySignal(), ds.Lit(input.Query)),
		ds.Init(ds.Signal[F]{Path: newFilterPath(s.Signal.Path)}, ds.Lit(input.NewFilter)),
		ds.Init(s.AddingFilter, ds.Lit(input.AddingFilter)),
		ds.Init(s.FirstField, ds.Lit(input.FirstField)),
		ds.Init(s.DraftSearch, ds.Lit(input.DraftSearch)),
		ds.Init(s.NextCursor, ds.Lit(input.NextCursor)),
		ds.Init(s.PageParams, ds.Lit(input.PageParams)),
	)
}

// transientPath marks a signal transient with a leading underscore, so Datastar leaves it out of requests, as
// signalgen does for persist:"false"
func transientPath(path string) string {
	return "_" + strings.TrimLeft(path, "_")
}
