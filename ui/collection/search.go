package collection

import (
	"github.com/factorialhq/factor/ds"
	"github.com/factorialhq/factor/ui"

	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// CQuerySearchBar is the collection's search input. It runs the search on Enter or after typing stops, with
// run_query, or re-rendering the whole page when none is given.
func CQuerySearchBar[Q, F, QS, FS, N, H, C any](
	ctx CRenderCtx[Q, F, QS, FS, N, H, C],
	run_query ...CRunQuery[Q],
) Node {
	id := ctx.Hids[CID_SEARCHBAR]
	draft_search_sig := ctx.QS.DraftSearch
	query_sig := ctx.QS.QuerySignal()
	// the query's search field, named as pkg/query's Query names it in JSON; the app query keeps that name because
	// data's TestQueryMirrorsPkgQuery pins its fields to pkg/query's
	finalized_search_sig := ds.Signal[string]{Path: query_sig.Path + ".search"}
	placeholder := ctx.app.searchPlaceholder(ctx.QueryNode)
	if placeholder == "" {
		placeholder = "Search..."
	}
	runQuery := CRunQueryAll(query_sig, ctx.Hids[CID_CONTENTBODY])
	if len(run_query) > 0 {
		runQuery = run_query[0]
	}
	common := map[string]string{
		"draftSearch":     draft_search_sig.JS(),
		"draftSearchName": draft_search_sig.JSName(),
		"finalizedSearch": finalized_search_sig.JS(),
		"runQuery":        runQuery.JS(),
	}
	common["updateQuery"] = ui.Fstr(`
		{{finalizedSearch}} = {{draftSearch}}
		{{runQuery}}
	`, common)
	events := struct {
		bindDraftSearch       Node
		onEnterUpdateQuery    Node
		onDebounceUpdateQuery Node
	}{
		bindDraftSearch: Data("bind", draft_search_sig.JSName()),
		onEnterUpdateQuery: Data("on:keydown", ui.Fstr(`
				if (evt.key === 'Enter') {
					// Let arrow navigation handle highlighted picker options.
					const arrowRoot = evt.currentTarget.closest('[data-arrow-list-root]')
					if (arrowRoot?.querySelector('[data-arrow-item][data-arrow-active]')) return
					evt.preventDefault()
					{{updateQuery}}
				}`,
			common,
		)),
		// Enter already ran this search; the trailing debounce shouldn't run it again.
		onDebounceUpdateQuery: Data("on:input__debounce.800ms", ui.Fstr(`
				if ({{finalizedSearch}} === {{draftSearch}}) return
				{{updateQuery}}`,
			common,
		)),
	}
	return ui.StyledInput(
		id, "",
		Data("testid", ctx.Tids.SearchBar),
		events.bindDraftSearch,
		events.onEnterUpdateQuery,
		events.onDebounceUpdateQuery,
		Placeholder(placeholder),
	)
}
