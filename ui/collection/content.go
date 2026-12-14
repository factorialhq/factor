package collection

import (
	"encoding/json"
	"fmt"

	"github.com/factorialhq/factor/ds"
	"github.com/factorialhq/factor/errs"
	"github.com/factorialhq/factor/ui"

	lucide "github.com/eduardolat/gomponents-lucide"
	"github.com/google/uuid"
	"github.com/starfederation/datastar-go/datastar"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// Look at pkg/ui/collection/collection.css for these classes true "tailwind" definitions
//
//	done to save space for tailwind rows
const kBaseListRowClass = "collection-list-row group"
const kBaseCardClass = "collection-card group"

// CollectionRowIDPrefix plus an item's id is the id of its row or card.
const CollectionRowIDPrefix = "collection-row-"
const kBaseTableRowClass = "collection-table-row group/row"
const kTableCellClass = "collection-cell"
const kTableFeatureCellClass = "collection-feature-cell"
const cTableFeatureHeaderClass = "collection-feature-header"

const CReorderHandleClass = ui.IconBtnClass + " !w-5 !h-8  cursor-grab !border-transparent !bg-transparent !shadow-none active:cursor-grabbing"

func CReorderHandle() Node {
	return Button(
		Type("button"),
		Class(CReorderHandleClass),
		Title("Drag to reorder"),
		Data("sortable-handle", "true"),
		Data("on:click", "evt.stopPropagation()"),
		lucide.GripVertical(Class("size-4")),
	)
}

func CReorderDropdownMenu(props ui.IconDropdownMenuProps) Node {
	props.InitialContentClass = CReorderHandleClass
	props.InitialContentAttrs = append(props.InitialContentAttrs, Data("sortable-handle", "true"))
	return ui.IconDropdownMenu(props)
}

func KColumn[T Collectable](header Node, cell func(T) Node) ui.TableColumn[T] {
	return ui.TableColumn[T]{Header: header, CellFunc: cell}
}

type KContentFeature[T Collectable] struct {
	ContainerAttrs          func(KFeatureCtx[T]) []Node
	HeaderNodes             func(KFeatureCtx[T]) []Node
	TableHeaderNodes        func(KFeatureCtx[T]) []Node
	TableLeadingHeaderNodes func(KFeatureCtx[T]) []Node
	/*
		 Think of one row as
			<div class="base-row {{RowClass}}" {{...RowAttrs}} {{...RowEndAttrs}}>
			  {{RowLeading}}
			  {{RowBody}}
			  {{RowTrailing}}
			</div>
	*/
	RowClass    func(KRowCtx[T]) string
	RowAttrs    func(KRowCtx[T]) []Node
	RowEndAttrs func(KRowCtx[T]) []Node
	RowLeading  func(KRowCtx[T]) []Node
	RowTrailing func(KRowCtx[T]) []Node
}

type KFeatureCtx[T Collectable] struct {
	Items         []T
	RenderMode    CollectionRenderMode
	ContentBodyId string
}

type KRowCtx[T Collectable] struct {
	Item   T
	Index  int
	IsLast bool
}

type KTableConfig[T Collectable] struct {
	Id           string
	BodyId       string
	TestIDs      CollectionTestIDs
	RenderMode   CollectionRenderMode
	Items        []T
	Columns      []ui.TableColumn[T]
	EmptyMessage string
	EmptyHint    string
	Features     []KContentFeature[T]
}

type PaginationProps[Q, F, QS, FS, N, H, C any] struct {
	Ctx CRenderCtx[Q, F, QS, FS, N, H, C]
	// Actions render just before the Previous/Next buttons.
	Actions []Node
}

func WithNextPrevPagination[T Collectable, Q, F, QS, FS, N, H, C any](props PaginationProps[Q, F, QS, FS, N, H, C]) KContentFeature[T] {
	ctx := props.Ctx
	paginationButtonClass := ui.ActionBtn + `
disabled:cursor-not-allowed
disabled:opacity-40
`
	paginationButtonHoverClass := `
hover:!bg-accent-soft
hover:!text-accent-soft-fg
`
	request := CRunQuery[Q]{
		QuerySig:    ctx.QS.QuerySignal(),
		RenderMode:  COLLECTION_RENDER_ALL,
		PushHistory: true,
		DisplayMode: &ctx.DisplayMode,
		GroupBy:     ctx.GroupBy,
		SubgroupBy:  ctx.SubgroupBy,
	}
	canPrevious := ctx.HasPreviousPage && ctx.PreviousCursor != ""
	previousClass := paginationButtonClass
	if canPrevious {
		previousClass += paginationButtonHoverClass
	}
	canNext := ctx.HasNextPage && ctx.NextCursor != ""
	nextClass := paginationButtonClass
	if canNext {
		nextClass += paginationButtonHoverClass
	}
	previousButton := Button(
		Type("button"),
		Class(previousClass),
		If(!canPrevious, Attr("disabled")),
		Aria("label", "Previous page"),
		If(canPrevious, Data("on:click", ui.Fstr(`
				{{selectedIds}} = []
				{{selectionAnchorId}} = ''
				{{query}}.pagination.cursor = {{cursor}}
				{{query}}.pagination.direction = "backward"
				{{request}}
			`, map[string]string{
			"query":             ctx.QS.QuerySignal().JS(),
			"cursor":            ds.Lit(ctx.PreviousCursor).JS(),
			"request":           request.JS(),
			"selectedIds":       ctx.CS.SelectedIds.JS(),
			"selectionAnchorId": ctx.CS.SelectionAnchorId.JS(),
		}))),
		Text("Previous"),
	)
	nextButton := Button(
		Type("button"),
		Class(nextClass),
		If(!canNext, Attr("disabled")),
		Aria("label", "Next page"),
		If(canNext, Data("on:click", ui.Fstr(`
				{{selectedIds}} = []
				{{selectionAnchorId}} = ''
				{{query}}.pagination.cursor = {{cursor}}
				{{query}}.pagination.direction = "forward"
				{{request}}
			`, map[string]string{
			"query":             ctx.QS.QuerySignal().JS(),
			"cursor":            ds.Lit(ctx.NextCursor).JS(),
			"request":           request.JS(),
			"selectedIds":       ctx.CS.SelectedIds.JS(),
			"selectionAnchorId": ctx.CS.SelectionAnchorId.JS(),
		}))),
		Text("Next"),
	)
	controls := func() Node {
		return Div(
			Class("order-last ml-auto flex items-center gap-1 py-1"),
			If(len(props.Actions) > 0, Div(Class("mr-2 flex items-center gap-2"), Group(props.Actions))),
			previousButton,
			nextButton,
		)
	}
	return KContentFeature[T]{
		HeaderNodes: func(KFeatureCtx[T]) []Node {
			return []Node{controls()}
		},
		TableHeaderNodes: func(KFeatureCtx[T]) []Node {
			return []Node{controls()}
		},
	}
}

func collectContainerAttrs[T Collectable](features []KContentFeature[T], ctx KFeatureCtx[T]) []Node {
	nodes := []Node{}
	for _, feature := range features {
		if feature.ContainerAttrs != nil {
			nodes = append(nodes, feature.ContainerAttrs(ctx)...)
		}
	}
	return nodes
}

func collectHeaderNodes[T Collectable](features []KContentFeature[T], ctx KFeatureCtx[T]) []Node {
	nodes := []Node{}
	for _, feature := range features {
		if feature.HeaderNodes != nil {
			nodes = append(nodes, feature.HeaderNodes(ctx)...)
		}
	}
	return nodes
}

func collectTableHeaderNodes[T Collectable](features []KContentFeature[T], ctx KFeatureCtx[T]) []Node {
	nodes := []Node{}
	for _, feature := range features {
		if feature.TableHeaderNodes != nil {
			nodes = append(nodes, feature.TableHeaderNodes(ctx)...)
		}
	}
	return nodes
}

func collectTableLeadingHeaderNodes[T Collectable](features []KContentFeature[T], ctx KFeatureCtx[T]) []Node {
	nodes := []Node{}
	for _, feature := range features {
		if feature.TableLeadingHeaderNodes != nil {
			nodes = append(nodes, feature.TableLeadingHeaderNodes(ctx)...)
		} else if feature.RowLeading != nil {
			nodes = append(nodes, Th(Class(cTableFeatureHeaderClass)))
		}
	}
	return nodes
}

func collectRowAttrs[T Collectable](features []KContentFeature[T], ctx KRowCtx[T]) []Node {
	nodes := []Node{}
	for _, feature := range features {
		if feature.RowAttrs != nil {
			nodes = append(nodes, feature.RowAttrs(ctx)...)
		}
	}
	return nodes
}

func collectRowClass[T Collectable](base string, features []KContentFeature[T], ctx KRowCtx[T]) string {
	cls := base
	for _, feature := range features {
		if feature.RowClass != nil {
			extra := feature.RowClass(ctx)
			if extra != "" {
				cls += " " + extra
			}
		}
	}
	return cls
}

// RowLeading = nodes before the row’s main content.
func collectRowLeading[T Collectable](features []KContentFeature[T], ctx KRowCtx[T]) []Node {
	nodes := []Node{}
	for _, feature := range features {
		if feature.RowLeading != nil {
			nodes = append(nodes, feature.RowLeading(ctx)...)
		}
	}
	return nodes
}

// RowTrailing = nodes after the row’s main content.
func collectRowTrailing[T Collectable](features []KContentFeature[T], ctx KRowCtx[T]) []Node {
	nodes := []Node{}
	for _, feature := range features {
		if feature.RowTrailing != nil {
			nodes = append(nodes, feature.RowTrailing(ctx)...)
		}
	}
	return nodes
}

func collectRowEndAttrs[T Collectable](features []KContentFeature[T], ctx KRowCtx[T]) []Node {
	nodes := []Node{}
	for _, feature := range features {
		if feature.RowEndAttrs != nil {
			nodes = append(nodes, feature.RowEndAttrs(ctx)...)
		}
	}
	return nodes
}

func countRowTrailingFeatures[T Collectable](features []KContentFeature[T]) int {
	count := 0
	for _, feature := range features {
		if feature.RowTrailing != nil {
			count++
		}
	}
	return count
}

func WithLeftBar[T Collectable](class func(T) string) KContentFeature[T] {
	return KContentFeature[T]{
		RowClass: func(ctx KRowCtx[T]) string {
			if class == nil {
				return ""
			}
			return class(ctx.Item)
		},
	}
}

type RefreshScopeProps struct {
	TargetID  string
	URL       string
	ScopeOnly bool
}

func RefreshScope(props RefreshScopeProps) Node {
	errs.AssertInternal(props.TargetID != "", "refresh scope target ID required")
	errs.AssertInternal(props.URL != "", "refresh scope URL required")
	return Group{
		Data("refresh-scope", props.URL),
		Data("refresh-scope-target", props.TargetID),
		If(props.ScopeOnly, Data("refresh-scope-only", "true")),
		If(!props.ScopeOnly, Attr("data-ignore-morph")),
	}
}

func CollectionItemLink(href string, children ...Node) Node {
	nodes := []Node{
		Href(href),
		// no click handler of its own: the selection container already ignores clicks on links
		Class("collection-link"),
	}
	nodes = append(nodes, children...)
	return A(nodes...)
}

func WithSelection[T Collectable](
	collectionSignals CollectionSignals,
	selectType CollectionSelectType,
	testIDs CollectionTestIDs,
) KContentFeature[T] {
	return WithSelectionWhere(collectionSignals, selectType, testIDs, func(item T) bool { return true })
}

func WithSelectionWhere[T Collectable](
	collectionSignals CollectionSignals,
	selectType CollectionSelectType,
	testIDs CollectionTestIDs,
	selectable func(T) bool,
) KContentFeature[T] {
	return withSelection(collectionSignals, selectType, testIDs, selectable, nil)
}

/*
WithCheckboxSelection is WithSelection for a list whose rows mostly get opened: only the checkbox cell toggles a
row's selection, and a click anywhere else on the row opens rowHref, like its own link. Links, buttons and
anything stopping the click (pickers, menus) keep their own behavior.
*/
func WithCheckboxSelection[T Collectable](
	collectionSignals CollectionSignals,
	selectType CollectionSelectType,
	testIDs CollectionTestIDs,
	rowHref func(T) string,
) KContentFeature[T] {
	errs.AssertInternal(rowHref != nil, "checkbox selection needs a row href")
	return withSelection(collectionSignals, selectType, testIDs, func(item T) bool { return true }, rowHref)
}

// a nil rowHref selects on a click anywhere on the row
func withSelection[T Collectable](
	collectionSignals CollectionSignals,
	selectType CollectionSelectType,
	testIDs CollectionTestIDs,
	selectable func(T) bool,
	rowHref func(T) string,
) KContentFeature[T] {
	// what a click has to land in to toggle a row, and what the rest of the row does instead
	toggleTarget, rowClick := "[data-collection-row]", "return"
	if rowHref != nil {
		toggleTarget = "[data-collection-select-cell]"
		rowClick = `{
			const href = row.dataset.collectionHref
			if (!href || evt.target.closest('button, input, select, textarea, label, [role=button]') || String(window.getSelection()) !== '') return
			if (evt.metaKey || evt.ctrlKey) window.open(href, '_blank')
			else window.location.assign(href)
			return
		}`
	}
	common := map[string]string{
		"areAllSelected":    collectionSignals.AreAllSelected.JS(),
		"visibleIds":        collectionSignals.VisibleIds.JS(),
		"selectedIds":       collectionSignals.SelectedIds.JS(),
		"selectionAnchorId": collectionSignals.SelectionAnchorId.JS(),
	}
	allowRange := "false"
	if selectType == COLLECTION_SELECT_MULTI_WITH_SELECTALL || selectType == COLLECTION_SELECT_MULTI_WITHOUT_SELECTALL {
		allowRange = "true"
	}
	toggleAllSelected := func(bodyID string) Node {
		return Data("on:click", ui.Fstr(`
			const selectedIds = {{areAllSelected}} ? [] : {{visibleIds}}
			{{selectedIds}} = selectedIds
			{{selectionAnchorId}} = ''
			ui.syncCollectionSelection(document.getElementById({{bodyId}}), selectedIds)
			`, map[string]string{
			"areAllSelected":    common["areAllSelected"],
			"visibleIds":        common["visibleIds"],
			"selectedIds":       common["selectedIds"],
			"selectionAnchorId": common["selectionAnchorId"],
			"bodyId":            ds.Lit(bodyID).JS(),
		},
		))
	}
	bindSelectedInfo := Data("text", ui.Fstr(`{{areAllSelected}} ? "Unselect All" : "Select All"`, common))

	return KContentFeature[T]{
		ContainerAttrs: func(ctx KFeatureCtx[T]) []Node {
			if selectType == COLLECTION_SELECT_OFF {
				return nil
			}
			return []Node{
				// rows carry no selection expressions of their own. This one effect paints them, and reading
				// visibleIds re-runs it when a page of rows is loaded or re-rendered
				Data("effect", ui.Fstr(
					"{{visibleIds}}; ui.syncCollectionSelection(document.getElementById({{bodyID}}), {{selectedIds}})",
					map[string]string{
						"visibleIds":  common["visibleIds"],
						"bodyID":      ds.Lit(ctx.ContentBodyId).JS(),
						"selectedIds": common["selectedIds"],
					},
				)),
				Data("on:mousedown", ui.Fstr("if (evt.shiftKey && evt.target.closest('{{toggleTarget}}')) evt.preventDefault()",
					map[string]string{"toggleTarget": toggleTarget})),
				Data("on:click", ui.Fstr(`
					const row = evt.target.closest('[data-collection-row]')
					if (!row || evt.target.closest('a')) return
					if (!evt.target.closest('{{toggleTarget}}')) {{rowClick}}
					const selection = ui.collectionSelectionFromEvent(
						evt,
						row.dataset.collectionId,
						{{selectedIds}},
						{{visibleIds}},
						{{selectionAnchorId}},
						{{allowRange}},
					)
					if (!selection) return
					evt.preventDefault()
					{{selectedIds}} = selection.selectedIds
					{{selectionAnchorId}} = selection.selectionAnchorId
					ui.syncCollectionSelection(evt.currentTarget, selection.selectedIds)
				`, map[string]string{
					"selectedIds":       common["selectedIds"],
					"visibleIds":        common["visibleIds"],
					"selectionAnchorId": common["selectionAnchorId"],
					"allowRange":        allowRange,
					"toggleTarget":      toggleTarget,
					"rowClick":          rowClick,
				})),
			}
		},
		HeaderNodes: func(ctx KFeatureCtx[T]) []Node {
			if selectType != COLLECTION_SELECT_MULTI_WITH_SELECTALL {
				return nil
			}
			return []Node{
				Div(
					Data("testid", testIDs.SelectAll),
					Class(kBaseListRowClass+" cursor-pointer"),
					Data("class:hidden", ui.Fstr("{{visibleIds}}.length == 0", common)),
					toggleAllSelected(ctx.ContentBodyId),
					ui.StyledCheckbox("mt-0.5", Data("bind", collectionSignals.AreAllSelected.JSName())),
					Span(Class("font-mono text-muted uppercase text-xs"), bindSelectedInfo),
				),
			}
		},
		TableLeadingHeaderNodes: func(ctx KFeatureCtx[T]) []Node {
			if selectType == COLLECTION_SELECT_OFF {
				return nil
			}
			if selectType != COLLECTION_SELECT_MULTI_WITH_SELECTALL {
				return []Node{Th(Class(cTableFeatureHeaderClass))}
			}
			selectNode := Div(
				Class("flex cursor-pointer justify-center"),
				Data("testid", testIDs.SelectAll),
				Data("class:hidden", ui.Fstr("{{visibleIds}}.length == 0", common)),
				toggleAllSelected(ctx.ContentBodyId),
				ui.StyledCheckbox("mt-0.5", Data("bind", collectionSignals.AreAllSelected.JSName()), Aria("label", "Select all on page")),
			)
			return []Node{
				Th(
					Class(cTableFeatureHeaderClass),
					selectNode,
				),
			}
		},
		RowAttrs: func(ctx KRowCtx[T]) []Node {
			if selectType == COLLECTION_SELECT_OFF || !selectable(ctx.Item) {
				return nil
			}
			nodes := []Node{Data("collection-row", "true"), Data("collection-id", ctx.Item.GetIdFromItem().String())}
			if rowHref != nil {
				nodes = append(nodes, Data("collection-href", rowHref(ctx.Item)))
			}
			return nodes
		},
		RowClass: func(ctx KRowCtx[T]) string {
			if selectType == COLLECTION_SELECT_OFF || !selectable(ctx.Item) {
				return ""
			}
			return "cursor-pointer"
		},
		RowLeading: func(ctx KRowCtx[T]) []Node {
			if selectType == COLLECTION_SELECT_OFF || !selectable(ctx.Item) {
				return nil
			}
			return []Node{
				Div(
					Class("flex justify-center"),
					Data("testid", testIDs.RowSelect),
					Data("collection-select-cell", "true"),
					Button(
						Type("button"),
						Role("checkbox"),
						Aria("label", "Select row"),
						Data("collection-selection-checkbox", "true"),
						Attr("data-ignore-morph", ""),
						// painted by the container's selection effect, see ui.syncCollectionSelection
						Attr("aria-checked", "false"),
						Class("collection-selection-checkbox"),
					),
				),
			}
		},
	}
}

func WithReorder[T Collectable](onReorder Node) KContentFeature[T] {
	return WithReorderBy(onReorder, func(item T) uuid.UUID { return item.GetIdFromItem() })
}

func WithReorderBy[T Collectable](onReorder Node, id func(T) uuid.UUID) KContentFeature[T] {
	return KContentFeature[T]{
		ContainerAttrs: func(ctx KFeatureCtx[T]) []Node {
			nodes := []Node{Data("sortable-reorder", "true")}
			if onReorder != nil {
				nodes = append(nodes, onReorder)
			}
			return nodes
		},
		RowAttrs: func(ctx KRowCtx[T]) []Node {
			return []Node{Data("sortable-id", id(ctx.Item).String())}
		},
		RowLeading: func(ctx KRowCtx[T]) []Node {
			return []Node{CReorderHandle()}
		},
	}
}

func WithReorderControls[T Collectable](onReorder Node, controls func(KRowCtx[T]) []Node) KContentFeature[T] {
	return KContentFeature[T]{
		ContainerAttrs: func(ctx KFeatureCtx[T]) []Node {
			nodes := []Node{Data("sortable-reorder", "true")}
			if onReorder != nil {
				nodes = append(nodes, onReorder)
			}
			return nodes
		},
		RowAttrs: func(ctx KRowCtx[T]) []Node {
			return []Node{
				Data("sortable-id", ctx.Item.GetIdFromItem().String()),
				Style("overflow: visible; content-visibility: visible;"),
			}
		},
		RowLeading: func(ctx KRowCtx[T]) []Node {
			return []Node{Div(
				Class("flex shrink-0 items-center"),
				Group(controls(ctx)),
			)}
		},
	}
}

type InfiniteScrollProps[Q, F, QS, FS, N, H, C any] struct {
	Ctx CRenderCtx[Q, F, QS, FS, N, H, C]
	// Route optionally overrides the request route. Empty uses the current page route.
	Route string
}

func WithInfiniteScroll[T Collectable, Q, F, QS, FS, N, H, C any](props InfiniteScrollProps[Q, F, QS, FS, N, H, C]) KContentFeature[T] {
	ctx := props.Ctx
	appending := ctx.RenderMode == COLLECTION_RENDER_ROWS && ctx.PatchMode == datastar.ElementPatchModeAppend
	// Datastar only re-runs an attribute whose value changed, and a refresh of the same rows (like the
	// page refresh after a bulk action) morphs them in place. The render id makes each render's attributes
	// new, so they run again
	renderId := ds.Lit(uuid.Must(uuid.NewV7()).String()).JS()
	setVisibleIds := func(expr string) Node {
		visibleIdsJSON, err := json.Marshal(ctx.VisibleIds)
		errs.AssertErrInternal(err, "Unable to convert list of visible ids to json")
		return Data("init", ui.Fstr(expr, map[string]string{
			"visibleIds":    ctx.CS.VisibleIds.JS(),
			"visibleIdVals": string(visibleIdsJSON),
			"renderId":      renderId,
		}))
	}
	return KContentFeature[T]{
		// Any render but an appended page replaces the body, so it replaces visibleIds too: stale ids from
		// pages appended since would otherwise keep rows that left the list selected, and select all would
		// select them. It sits on the body, not the last row, so an empty result resets it as well
		ContainerAttrs: func(KFeatureCtx[T]) []Node {
			if appending {
				return nil
			}
			return []Node{setVisibleIds(`{{renderId}}; {{visibleIds}} = {{visibleIdVals}}`)}
		},
		RowEndAttrs: func(rowCtx KRowCtx[T]) []Node {
			if !rowCtx.IsLast {
				return nil
			}
			// every appended page joins visibleIds, the last one included, so select all covers it and the
			// selection effect (which reads visibleIds) syncs the new rows. Deduped so a re-render is harmless
			extendVisibleIds := If(appending, setVisibleIds(`{{visibleIds}} = [...new Set([...{{visibleIds}}, ...{{visibleIdVals}}])]`))
			if ctx.NextCursor == "" {
				return []Node{extendVisibleIds}
			}
			request := CRunQueryRows(
				ctx.QS.QuerySignal(),
				props.Route,
				datastar.ElementPatchModeAppend,
				ctx.Hids[CID_CONTENTBODY],
				false,
			)
			request.RootId = ctx.Hids[CID_ROOT]
			request.DisplayMode = &ctx.DisplayMode
			request.GroupBy = ctx.GroupBy
			request.SubgroupBy = ctx.SubgroupBy
			request.KanbanColumn = ctx.KanbanColumn
			return []Node{
				extendVisibleIds,
				// the render id re-arms it when a refresh morphs this row in place, or the next page never loads
				Data("on-intersect__once", ui.Fstr(`
					{{renderId}}
					{{query}}.pagination.cursor = {{nextCursor}}
					{{runQuery}}
				`, map[string]string{
					"renderId":   renderId,
					"query":      ctx.QS.QuerySignal().JS(),
					"nextCursor": ds.Lit(ctx.NextCursor).JS(),
					"runQuery":   request.JS(),
				})),
			}
		},
	}
}

func KItems[T Collectable, Q, F, QS, FS, N, H, C any](
	ctx CRenderCtx[Q, F, QS, FS, N, H, C], items []T, emptyMessage string, row func(T) Node, features ...KContentFeature[T],
) Node {
	return kItems(ctx, items, emptyMessage, row, features, kItemsLayout{
		RowClass: kBaseListRowClass, BodyClass: "space-y-0.5", ContentClass: "flex flex-col bg-surface",
	})
}

// KGallery is KItems as a grid of cards instead of a stack of rows, for items that are edited where they are listed.
func KGallery[T Collectable, Q, F, QS, FS, N, H, C any](
	ctx CRenderCtx[Q, F, QS, FS, N, H, C], items []T, emptyMessage string, card func(T) Node, features ...KContentFeature[T],
) Node {
	return kItems(ctx, items, emptyMessage, card, features, kItemsLayout{
		RowClass:     kBaseCardClass,
		BodyClass:    "grid grid-cols-[repeat(auto-fill,minmax(20rem,1fr))] gap-3 p-3",
		ContentClass: "flex flex-col",
	})
}

type kItemsLayout struct {
	RowClass     string
	BodyClass    string
	ContentClass string
}

func kItems[T Collectable, Q, F, QS, FS, N, H, C any](
	ctx CRenderCtx[Q, F, QS, FS, N, H, C], items []T, emptyMessage string, row func(T) Node, features []KContentFeature[T], layout kItemsLayout,
) Node {
	featureCtx := KFeatureCtx[T]{
		Items:         items,
		RenderMode:    ctx.RenderMode,
		ContentBodyId: ctx.Hids[CID_CONTENTBODY],
	}
	rows := make([]Node, 0, len(items))
	for i, item := range items {
		rowCtx := KRowCtx[T]{
			Item:   item,
			Index:  i,
			IsLast: i == len(items)-1,
		}
		nodes := []Node{
			ID(CollectionRowIDPrefix + item.GetIdFromItem().String()),
			Class(collectRowClass(layout.RowClass, features, rowCtx)),
			Data("testid", ctx.Tids.Row),
		}
		nodes = append(nodes, collectRowAttrs(features, rowCtx)...)
		nodes = append(nodes, collectRowEndAttrs(features, rowCtx)...)
		nodes = append(nodes, collectRowLeading(features, rowCtx)...)
		nodes = append(nodes, row(item))
		nodes = append(nodes, collectRowTrailing(features, rowCtx)...)
		rows = append(rows, Div(nodes...))
	}

	bodyNodes := []Node{
		ID(featureCtx.ContentBodyId),
		Data("testid", ctx.Tids.ContentBody),
		Class(layout.BodyClass),
	}
	bodyNodes = append(bodyNodes, collectContainerAttrs(features, featureCtx)...)
	bodyNodes = append(bodyNodes, Group(rows))
	if len(items) == 0 {
		bodyNodes = append(bodyNodes, Div(
			Class("col-span-full p-4 font-sans text-xs uppercase text-muted"),
			Text(emptyMessage),
			If(ctx.EmptyHint != "", P(Class("mt-1 normal-case"), Text(ctx.EmptyHint))),
		))
	}
	body := Div(bodyNodes...)

	if ctx.RenderMode == COLLECTION_RENDER_ROWS && ctx.PatchMode == datastar.ElementPatchModeAppend {
		return Group(rows)
	}
	if ctx.RenderMode == COLLECTION_RENDER_ROWS {
		return body
	}

	nodes := []Node{
		ID(ctx.Hids[CID_CONTENT]),
		Data("testid", ctx.Tids.Content),
		Class(layout.ContentClass),
	}
	headerNodes := collectHeaderNodes(features, featureCtx)
	if len(headerNodes) > 0 {
		nodes = append(nodes, Div(
			Class("sticky -top-2 z-20 flex w-full shrink-0 items-center gap-3 border-b border-border bg-surface px-2"),
			Group(headerNodes),
		))
	}
	nodes = append(nodes, body)
	return Div(nodes...)
}

func KGoldenTable[T Collectable](cfg KTableConfig[T]) Node {
	featureCtx := KFeatureCtx[T]{
		Items:         cfg.Items,
		RenderMode:    cfg.RenderMode,
		ContentBodyId: cfg.BodyId,
	}

	headerCells := collectTableLeadingHeaderNodes(cfg.Features, featureCtx)
	for _, col := range cfg.Columns {
		headerCells = append(headerCells, Th(H3(Class("px-2 py-1.5 text-left text-[10px] text-muted"), col.Header)))
	}
	for range countRowTrailingFeatures(cfg.Features) {
		headerCells = append(headerCells, Th(Class(cTableFeatureHeaderClass)))
	}

	rows := make([]Node, 0, len(cfg.Items))
	for i, item := range cfg.Items {
		rowCtx := KRowCtx[T]{
			Item:   item,
			Index:  i,
			IsLast: i == len(cfg.Items)-1,
		}
		nodes := []Node{
			Class(collectRowClass(kBaseTableRowClass, cfg.Features, rowCtx)),
			Data("testid", cfg.TestIDs.Row),
		}
		nodes = append(nodes, collectRowAttrs(cfg.Features, rowCtx)...)
		nodes = append(nodes, collectRowEndAttrs(cfg.Features, rowCtx)...)
		for _, node := range collectRowLeading(cfg.Features, rowCtx) {
			nodes = append(nodes, Td(Class(kTableFeatureCellClass), node))
		}
		for _, col := range cfg.Columns {
			nodes = append(nodes, Td(Class(kTableCellClass), col.CellFunc(item)))
		}
		for _, node := range collectRowTrailing(cfg.Features, rowCtx) {
			nodes = append(nodes, Td(Class(kTableFeatureCellClass), node))
		}
		rows = append(rows, Tr(nodes...))
	}

	if cfg.RenderMode == COLLECTION_RENDER_ROWS {
		return Group(rows)
	}

	if len(cfg.Items) == 0 {
		rows = append(rows, Tr(
			Td(
				Class(kTableCellClass),
				ColSpan(fmt.Sprintf("%d", len(headerCells))),
				Div(Class("p-4 font-sans text-xs uppercase text-muted"), Text(cfg.EmptyMessage), If(cfg.EmptyHint != "", P(Class("mt-1 normal-case"), Text(cfg.EmptyHint)))),
			),
		))
	}

	nodes := []Node{
		ID(cfg.Id),
		Data("testid", cfg.TestIDs.Content),
		Class("flex flex-col overflow-y-auto bg-surface"),
	}
	tableHeaderNodes := collectTableHeaderNodes(cfg.Features, featureCtx)
	if len(tableHeaderNodes) > 0 {
		nodes = append(nodes, Div(
			Class("flex w-full shrink-0 items-center gap-3 border-b border-border bg-surface px-2"),
			Group(tableHeaderNodes),
		))
	}
	tbodyNodes := []Node{
		Class(""),
		ID(cfg.BodyId),
		Data("testid", cfg.TestIDs.ContentBody),
	}
	tbodyNodes = append(tbodyNodes, collectContainerAttrs(cfg.Features, featureCtx)...)
	tbodyNodes = append(tbodyNodes, Group(rows))
	nodes = append(nodes, Div(
		Class("max-h-[calc(100dvh-7rem)] overflow-auto"),
		Table(
			Class("min-w-full border-collapse"),
			THead(
				Class("sticky top-0 z-20 border-b border-border bg-bg ltr:text-left rtl:text-right"),
				Tr(headerCells...),
			),
			TBody(tbodyNodes...),
		),
	))
	return Div(nodes...)
}
