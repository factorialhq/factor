package collection

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/factorialhq/factor/ds"
	"github.com/factorialhq/factor/errs"
	"github.com/factorialhq/factor/pagination"
	"github.com/factorialhq/factor/query"
	"github.com/factorialhq/factor/ui"

	"github.com/aarondl/opt/null"
	"github.com/google/uuid"
	"github.com/starfederation/datastar-go/datastar"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

type Collectable interface {
	GetIdFromItem() uuid.UUID
}

// Query is the constraint on the app's query type: Engine is the query as pkg/query's, whose node, relationship and
// operator names are the app's types
type Query[N, R query.Name, O query.Operator] interface {
	Engine() query.Query[N, R, O]
}

// App is the app's side of its collections: how one reads the app's types. Make it once with NewApp and hand it to
// CollectionCtx_New.
type App[Q, F, QS, FS, N, H any] struct {
	querySignals      func(prefix string) QuerySignals[Q, F, QS, FS]
	queryNode         func(q Q) (N, bool)
	searchPlaceholder func(node N) string
	search            func(q Q) string
	pagination        func(q Q) pagination.Request
	filterIds         func(q Q) []string
	withFilterList    func(q Q) Q
	withPagination    func(q Q, page pagination.Request) Q
	newFilter         func() F
	filterId          func(f F) string
	filterHooks       func() H
}

/*
NewApp is the app's side of its collections:
  - querySignals is QuerySignals_New with the app's signal types
  - queryNode is the query node a root node name names, ok false for none
  - searchPlaceholder is a query node's search bar placeholder, blank for the default
  - withFilterList is q with its filters a list rather than null, so the client can add to them
  - withPagination is q asking for page, e.g. a picker's first page of its own size
  - newFilter is the blank filter the filter editor starts from
  - filterId is a filter's id, the one the client matches filters by
  - filterHooks is the filter UI's app behavior, which every collection carries
*/
func NewApp[Q Query[NN, R, O], F, QS, FS, N, H any, NN, R query.Name, O query.Operator](
	querySignals func(prefix string) QuerySignals[Q, F, QS, FS],
	queryNode func(root NN) (N, bool),
	searchPlaceholder func(node N) string,
	withFilterList func(q Q) Q,
	withPagination func(q Q, page pagination.Request) Q,
	newFilter func() F,
	filterId func(f F) string,
	filterHooks func() H,
) App[Q, F, QS, FS, N, H] {
	return App[Q, F, QS, FS, N, H]{
		querySignals:      querySignals,
		queryNode:         func(q Q) (N, bool) { return queryNode(q.Engine().RootNodeName) },
		searchPlaceholder: searchPlaceholder,
		search:            func(q Q) string { return q.Engine().Search },
		pagination:        func(q Q) pagination.Request { return q.Engine().Pagination },
		filterIds: func(q Q) []string {
			filters := q.Engine().Filters
			ids := make([]string, len(filters))
			for i, filter := range filters {
				ids[i] = filter.Id
			}
			return ids
		},
		withFilterList: withFilterList,
		withPagination: withPagination,
		newFilter:      newFilter,
		filterId:       filterId,
		filterHooks:    filterHooks,
	}
}

type CollectionURLParm string

const (
	// universally collection-supported
	CParamQ           CollectionURLParm = "q"
	CParamDisplay                       = "display"
	CParamRootId                        = "rootId"
	CParamRender                        = "render"
	CParamPatchMode                     = "patch"
	CParamPatchTarget                   = "patchTarget"
	// group by
	CParamGroupBy    = "groupBy"
	CParamSubgroupBy = "subgroupBy"
	// marks a kanban column's rows request, which renders compact cards rather than the flat list
	CParamKanbanColumn = "kanbanColumn"
	// the saved view the page was opened from, so its menu can offer to update it
	CParamSavedView = "savedView"
)

// The params that describe any collection page rather than one request. A search, sort or filter re-rendering the
// page keeps them from the current URL, along with the page's own (CollectionInput.PageParams).
var pageURLParams = []CollectionURLParm{
	CParamDisplay,
	CParamGroupBy,
	CParamSubgroupBy,
	CParamSavedView,
}

var pageURLParamsJS = func() string {
	encoded, err := json.Marshal(pageURLParams)
	errs.AssertErrInternal(err, "marshal page URL params")
	return string(encoded)
}()

type CollectionURLParams[Q any] struct {
	Query         *Q
	DisplayMode   *CollectionDisplayMode
	RootId        string
	RenderMode    *CollectionRenderMode
	PatchMode     *datastar.ElementPatchMode
	PatchTargetId string
	GroupBy       string
	SubgroupBy    string
	KanbanColumn  bool
}

func (params CollectionURLParams[Q]) RelativeURL() string {
	values := url.Values{}
	if params.Query != nil {
		queryJSON, err := json.Marshal(params.Query)
		errs.AssertErrInternal(err, "marshal collection URL query")
		values.Set(string(CParamQ), base64.RawURLEncoding.EncodeToString(queryJSON))
	}
	if params.DisplayMode != nil {
		values.Set(string(CParamDisplay), params.DisplayMode.String())
	}
	if params.RootId != "" {
		values.Set(string(CParamRootId), params.RootId)
	}
	if params.RenderMode != nil {
		values.Set(string(CParamRender), params.RenderMode.String())
	}
	if params.PatchMode != nil {
		values.Set(string(CParamPatchMode), string(*params.PatchMode))
	}
	// A collection's root is also its patch target unless a different target is
	// explicitly needed. Avoid sending the same long ID twice in picker URLs.
	if params.PatchTargetId != "" && params.PatchTargetId != params.RootId {
		values.Set(string(CParamPatchTarget), params.PatchTargetId)
	}
	if params.GroupBy != "" {
		values.Set(string(CParamGroupBy), params.GroupBy)
	}
	if params.SubgroupBy != "" {
		values.Set(string(CParamSubgroupBy), params.SubgroupBy)
	}
	if params.KanbanColumn {
		values.Set(string(CParamKanbanColumn), "true")
	}
	encoded := values.Encode()
	if encoded == "" {
		return ""
	}
	return "?" + encoded
}

type CollectionInput[Q, C any] struct {
	// Any or all of these may be specified, Finish validates and sets any defaults
	DisplayMode   CollectionDisplayMode
	Query         Q
	RenderMode    CollectionRenderMode
	RootId        string
	PatchMode     datastar.ElementPatchMode
	PatchTargetId string
	GroupBy       string
	SubgroupBy    string
	KanbanColumn  bool
	// The URL params only this page reads, like a visibility toggle or which tab is open, kept like the universal
	// ones (see pageURLParams). Declared by the page next to where it reads them, so they don't leak into every
	// other collection page's URLs. The page validates their values itself.
	PageParams []CollectionURLParm
	// the viewer's saved views, and the one named by the URL when they can see it
	SavedViews CSavedViews[C]
	// shown under an empty list's message, e.g. that the visibility toggles are hiding rows
	EmptyHint string
	validated bool
}

// Finish validates input and sets its defaults. CollectionCtx_New checks its query's root node, which only the app
// knows.
func (input CollectionInput[Q, C]) Finish() CollectionInput[Q, C] {
	errs.AssertInternal(input.RootId != "", "collection input root id required")
	if input.PatchTargetId == "" {
		input.PatchTargetId = GetCollectionIds(input.RootId)[CID_CONTENTBODY] // not sure if should keep this
	}
	input.validated = true
	return input
}

func (input CollectionInput[Q, C]) assertValidated() { // always called in Collection()
	errs.AssertInternal(input.validated, "collection input must be finished before rendering")
}

// A collection page's view menu (see CollectionInput.SavedViews): the views it lists, and the one the page was opened
// from. The page builds it from its own data (components.CollectionSavedViews).
type CSavedViews[C any] struct {
	Views []CSavedView
	// null when the page wasn't opened from a view, or from one the viewer can't see
	Active null.Val[CSavedViewActive[C]]
}

// A view the menu lists. Href opens it.
type CSavedView struct {
	Id   uuid.UUID
	Name string
	Href string
}

// The view the page was opened from, and what the viewer can do with it.
type CSavedViewActive[C any] struct {
	Id         uuid.UUID
	Name       string
	Collection C
	// the queue of an SVC_QUEUE view, uuid.Nil otherwise
	QueueId  uuid.UUID
	IsShared bool
	// its stored state no longer applies, so it opens the page as it is by default
	NeedsUpdate bool
	CanManage   bool
	IsFavorite  bool
}

// The custom fields a collection's create form and bulk editor show (see CRenderCtx.CreateFields). The page's own
// type (components.CreateFields): the collection only carries it from the handler to the page's controls.
type CCreateFields interface {
	CollectionCreateFields()
}

type CRenderCtx[Q, F, QS, FS, N, H, C any] struct {
	// nil when the page has none
	CreateFields    CCreateFields
	CS              CollectionSignals
	DisplayMode     CollectionDisplayMode
	Hids            map[CollectionHtmlId]string // html ids
	NextCursor      string
	PreviousCursor  string
	HasNextPage     bool
	HasPreviousPage bool
	QueryNode       N
	PatchMode       datastar.ElementPatchMode
	GroupBy         string
	SubgroupBy      string
	KanbanColumn    bool
	QS              QuerySignals[Q, F, QS, FS]
	Query           Q
	Tids            CollectionTestIDs // test ids
	RenderMode      CollectionRenderMode
	VisibleIds      []uuid.UUID
	// see CollectionInput.PageParams
	PageParams []CollectionURLParm
	// see CollectionInput.SavedViews
	SavedViews CSavedViews[C]
	// see CollectionInput.EmptyHint
	EmptyHint string
	// the filter UI's app behavior
	FilterHooks H

	app App[Q, F, QS, FS, N, H]
}

type CRenderFunc[Q, F, QS, FS, N, H, C any] func(CRenderCtx[Q, F, QS, FS, N, H, C]) Node
type CRenderContentFunc[T Collectable, Q, F, QS, FS, N, H, C any] func(CRenderCtx[Q, F, QS, FS, N, H, C], []T) Node

// USE THIS FUNCTION TO DECLARE NEW CONTEXT
func CollectionCtx_New[T Collectable, Q, F, QS, FS, N, H, C any](
	app App[Q, F, QS, FS, N, H],
	result pagination.Result[T],
	input CollectionInput[Q, C],
) CRenderCtx[Q, F, QS, FS, N, H, C] {
	input.assertValidated()
	qn, ok := app.queryNode(input.Query)
	errs.AssertInternal(ok, "expected valid query node")
	visibleIds := make([]uuid.UUID, 0, len(result.Items))
	for _, item := range result.Items {
		visibleIds = append(visibleIds, item.GetIdFromItem())
	}
	return CRenderCtx[Q, F, QS, FS, N, H, C]{
		CS:              CollectionSignals_New(ds.SignalNamespace(input.RootId)),
		DisplayMode:     input.DisplayMode,
		Hids:            GetCollectionIds(input.RootId),
		NextCursor:      result.NextCursor,
		PreviousCursor:  result.PreviousCursor,
		HasNextPage:     result.HasNextPage,
		HasPreviousPage: result.HasPreviousPage,
		QueryNode:       qn,
		PatchMode:       input.PatchMode,
		GroupBy:         input.GroupBy,
		SubgroupBy:      input.SubgroupBy,
		KanbanColumn:    input.KanbanColumn,
		QS:              app.querySignals(ds.SignalNamespace(input.RootId)),
		Query:           app.withFilterList(input.Query),
		RenderMode:      input.RenderMode,
		Tids:            GetCollectionTestIDs(input.RootId),
		VisibleIds:      visibleIds,
		PageParams:      input.PageParams,
		SavedViews:      input.SavedViews,
		EmptyHint:       input.EmptyHint,
		FilterHooks:     app.filterHooks(),
		app:             app,
	}
}

func Collection[T Collectable, Q, F, QS, FS, N, H, C any](
	ctx CRenderCtx[Q, F, QS, FS, N, H, C],
	items []T,
	render_controls CRenderFunc[Q, F, QS, FS, N, H, C],
	render_content CRenderContentFunc[T, Q, F, QS, FS, N, H, C],
	// If ever need to arrange controls and content further could offer a nillable
	//	layout argument to Collection that takes the two functions as inputs and returns a Node
) Node {
	if render_controls == nil {
		render_controls = func(ctx CRenderCtx[Q, F, QS, FS, N, H, C]) Node {
			return nil
		}
	}
	if render_content == nil {
		render_content = func(ctx CRenderCtx[Q, F, QS, FS, N, H, C], items []T) Node {
			return nil
		}
	}
	switch ctx.RenderMode {
	case COLLECTION_RENDER_ALL:
		return Div(
			ID(ctx.Hids[CID_ROOT]),
			If(ctx.DisplayMode == COLLECTION_DISPLAY_KANBAN, Class("flex h-full min-h-0 flex-col")),
			cRenderBase(&ctx),
			render_controls(ctx),
			render_content(ctx, items),
		)
	case COLLECTION_RENDER_ROWS:
		return render_content(ctx, items)
	default:
		return nil
	}
}

func cRenderBase[Q, F, QS, FS, N, H, C any](ctx *CRenderCtx[Q, F, QS, FS, N, H, C]) Node {
	if ctx.RenderMode == COLLECTION_RENDER_ROWS {
		return nil
	}
	errs.AssertInternal(ctx.app.search != nil, "collection context must come from CollectionCtx_New")
	pageParams := make([]string, 0, len(ctx.PageParams))
	for _, p := range ctx.PageParams {
		pageParams = append(pageParams, string(p))
	}
	collectionSignalsInit := ds.Signals[CollectionSignals](
		ds.Init(ctx.CS.SelectedIds, ds.Raw[[]uuid.UUID](ctx.CS.SelectedIds.JS()+" ?? []")),
		ds.Init(ctx.CS.VisibleIds, ds.Lit(ctx.VisibleIds)),
		ds.Init(ctx.CS.SelectionAnchorId, ds.Lit("")),
		ds.Init(ctx.CS.AreAllSelected, ds.Lit(false)),
	)
	events := struct {
		onNavBackOrForwardReloadIfNeeded Node
		initCollectionSignals            Node
		initComputedCollectionSignals    Node
		initQuerySignals                 Node
	}{
		initCollectionSignals: Div( // not exactly an event, but the ID makes it easier to debug signals right away
			ID(ctx.Hids[CID_ROOTSIGNALS]),
			Data("signals", collectionSignalsInit.JS()),
		),
		initComputedCollectionSignals: Data("computed", ui.Fstr(`{
				'{{areAllSelected}}': () => {
					const visibleIds = Array.isArray({{visibleIds}}) ? {{visibleIds}} : []
					const selectedIds = Array.isArray({{selectedIds}}) ? {{selectedIds}} : []
					return visibleIds.every(id => selectedIds.includes(id))
				}
			}`,
			map[string]string{
				"visibleIds":     ctx.CS.VisibleIds.JS(),
				"selectedIds":    ctx.CS.SelectedIds.JS(),
				"areAllSelected": ctx.CS.AreAllSelected.JSName(),
			},
		)),
		initQuerySignals: Div(
			ID(ctx.Hids[CID_QUERYCONTROLSIGNALS]),
			Data("signals", ctx.QS.InitExpr(QuerySignalsInput[Q, F]{
				Query:        ctx.Query,
				NewFilter:    ctx.app.newFilter(),
				AddingFilter: false,
				DraftSearch:  ctx.app.search(ctx.Query),
				NextCursor:   ctx.NextCursor,
				PageParams:   pageParams,
			}).JS()),
		),
		onNavBackOrForwardReloadIfNeeded: Data("on:popstate__window", "location.reload()"),
	}
	return Group{
		events.initCollectionSignals,
		events.initQuerySignals,
		events.initComputedCollectionSignals,
		events.onNavBackOrForwardReloadIfNeeded,
		// Div(
		// 	events.initComputedCollectionSignals,
		// 	events.onNavBackOrForwardReloadIfNeeded,
		// ),
	}
}

type CRunQuery[Q any] struct {
	QuerySig        ds.Signal[Q]
	Route           string
	RootId          string
	GroupBy         string
	SubgroupBy      string
	KanbanColumn    bool
	RenderMode      CollectionRenderMode
	PatchMode       datastar.ElementPatchMode
	PatchTargetId   string
	DisplayMode     *CollectionDisplayMode
	ClearTargetId   string
	ResetPagination bool
	ResetSelection  bool
	PushHistory     bool
	BoolURLParams   []CRunQueryBoolURLParam
	URLParams       []CRunQueryURLParam
}

type CRunQueryBoolURLParam struct {
	Name    CollectionURLParm
	Enabled ds.Expr[bool]
}

// a page URL param the request sets to Value
type CRunQueryURLParam struct {
	Name  CollectionURLParm
	Value string
}

// a checkbox's onchange that re-runs the page's query with a page URL param set to whether it's checked, e.g. a
// show completed switch
func CToggleURLParamJS[Q, F, QS, FS, N, H, C any](ctx CRenderCtx[Q, F, QS, FS, N, H, C], param CollectionURLParm) string {
	runQuery := CRunQueryAll(ctx.QS.QuerySignal(), ctx.Hids[CID_CONTENTBODY])
	runQuery.BoolURLParams = []CRunQueryBoolURLParam{{
		Name:    param,
		Enabled: ds.Raw[bool]("evt.target.checked"),
	}}
	return runQuery.JS()
}

// a click that re-runs the page's query, from its first page, with a page URL param set to value, e.g. one of a
// segmented control's choices
func CSetURLParamJS[Q, F, QS, FS, N, H, C any](ctx CRenderCtx[Q, F, QS, FS, N, H, C], param CollectionURLParm, value string) string {
	runQuery := CRunQueryAll(ctx.QS.QuerySignal(), ctx.Hids[CID_CONTENTBODY])
	runQuery.URLParams = []CRunQueryURLParam{{Name: param, Value: value}}
	return runQuery.JS()
}

func (c CRunQuery[Q]) JS() string {
	return c.js(c.QuerySig.Expr())
}

// This func spreads the Query into a new object then updates that object with the fields' keys and values
func (c CRunQuery[Q]) JSWith(fields ...ds.Field) string {
	return c.js(ds.ExtendObj[Q](c.QuerySig.Expr(), fields...))
}

func (c CRunQuery[Q]) js(queryExpr ds.Expr[Q]) string {
	renderMode := c.RenderMode
	route := "window.location.pathname"
	if c.Route != "" {
		route = ds.Lit(c.Route).JS()
	}
	params := CollectionURLParams[Q]{
		RootId:       c.RootId,
		GroupBy:      c.GroupBy,
		SubgroupBy:   c.SubgroupBy,
		KanbanColumn: c.KanbanColumn,
		DisplayMode:  c.DisplayMode,
	}
	if renderMode != COLLECTION_RENDER_ALL {
		params.RenderMode = &renderMode
	}
	if c.PatchTargetId != "" {
		patchMode := c.PatchMode
		params.PatchMode = &patchMode
		params.PatchTargetId = c.PatchTargetId
	}
	common := map[string]string{
		"query":       queryExpr.JS(),
		"relativeURL": params.RelativeURL(),
		"route":       route,
	}
	resetPagination := ""
	if c.ResetPagination {
		resetPagination = "query.pagination = {}"
	}
	resetSelection := ""
	if c.ResetSelection {
		selectionPrefix := strings.TrimSuffix(c.QuerySig.Path, "query")
		resetSelection = ui.Fstr(`${{prefix}}selectedIds = []
			${{prefix}}selectionAnchorId = ''`, map[string]string{"prefix": selectionPrefix})
	}
	pushHistory := ""
	refreshLive := ""
	if c.PushHistory {
		pushHistory = `window.history.pushState(null, "", url)`
		refreshLive = `document.getElementById("live-page-connection")?.dispatchEvent(new Event("factorial-query-change"))`
	}
	clearTarget := ""
	if c.ClearTargetId != "" {
		clearTarget = fmt.Sprintf(`document.getElementById(%q)?.replaceChildren()`, c.ClearTargetId)
	}
	boolURLParams := ""
	for _, param := range c.BoolURLParams {
		boolURLParams += ui.Fstr(`
			if ({{enabled}}) url.searchParams.set({{name}}, "true")
			else url.searchParams.delete({{name}})
		`, map[string]string{
			"enabled": param.Enabled.JS(),
			"name":    ds.Lit(string(param.Name)).JS(),
		})
	}
	for _, param := range c.URLParams {
		boolURLParams += fmt.Sprintf("\nurl.searchParams.set(%s, %s)\n",
			ds.Lit(string(param.Name)).JS(), ds.Lit(param.Value).JS())
	}
	// a request back to the current page keeps the page's params (display mode, grouping, and the page's own,
	// like visibility toggles) unless it sets them itself, so e.g. a search on a kanban stays a kanban. Requests to
	// another route, like a picker's, set everything they need and inherit nothing.
	keepPageParams := ""
	if c.Route == "" {
		ownParams := "$" + strings.TrimSuffix(c.QuerySig.Path, "query") + "pageParams"
		keepPageParams = ui.Fstr(`
			const currentParams = new URL(window.location.href).searchParams
			for (const name of [...{{pageParams}}, ...(Array.isArray({{ownParams}}) ? {{ownParams}} : [])]) {
				const value = currentParams.get(name)
				if (value && !url.searchParams.has(name)) url.searchParams.set(name, value)
			}
		`, map[string]string{"pageParams": pageURLParamsJS, "ownParams": ownParams})
	}
	common["keepPageParams"] = keepPageParams
	common["clearTarget"] = clearTarget
	common["resetPagination"] = resetPagination
	common["resetSelection"] = resetSelection
	common["pushHistory"] = pushHistory
	common["refreshLive"] = refreshLive
	common["boolURLParams"] = boolURLParams
	return ui.Fstr(`
			const query = JSON.parse(JSON.stringify({{query}}))
			{{resetSelection}}
			{{resetPagination}}
			{{clearTarget}}
			const queryURL = ui.buildUrlWithParam(true, "q", query)
			const url = new URL({{route}} + "{{relativeURL}}", window.location.href)
			url.searchParams.set("q", queryURL.searchParams.get("q"))
			{{keepPageParams}}
			{{boolURLParams}}
			{{pushHistory}}
			{{refreshLive}}
			@get(url.pathname + url.search, {payload: {}})
		`, common)
}

func CRunQueryAll[Q any](
	querySig ds.Signal[Q],
	contentBodyId string,
) CRunQuery[Q] {
	return CRunQuery[Q]{
		QuerySig:        querySig,
		RenderMode:      COLLECTION_RENDER_ALL,
		ClearTargetId:   contentBodyId,
		ResetPagination: true,
		PushHistory:     true,
		ResetSelection:  true,
	}
}

func CRunQueryRows[Q any](
	querySig ds.Signal[Q],
	route string,
	patchMode datastar.ElementPatchMode,
	patchTargetId string,
	resetPagination bool,
) CRunQuery[Q] {
	return CRunQuery[Q]{
		QuerySig:        querySig,
		Route:           route,
		RenderMode:      COLLECTION_RENDER_ROWS,
		PatchMode:       patchMode,
		PatchTargetId:   patchTargetId,
		ResetPagination: resetPagination,
	}
}
