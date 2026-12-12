package collection

import (
	"encoding/json"
	"log"
	"slices"
	"strconv"
	"strings"

	"github.com/factorialhq/factor/ds"
	"github.com/factorialhq/factor/errs"
	"github.com/factorialhq/factor/query"
	"github.com/factorialhq/factor/ui"

	lucide "github.com/eduardolat/gomponents-lucide"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

const filterBtn = filterBaseBtn

const filterPickerBtn = `
` + ui.ActionBtn + `
w-full
justify-start
!bg-fill
!px-2.5
shadow-none
`

const filterBaseBtn = ui.CompactActionBtn + `
font-sans
font-bold
uppercase
tracking-wider
`

const filterFieldControl = `
h-[34px]
w-full
border
border-border
bg-fill
px-2.5
text-sm
text-fg
outline-none
transition-colors
focus:border-accent
focus:ring-2
focus:ring-ring
`

const activeFilterList = "order-1 flex w-full basis-full flex-wrap gap-1.5"
const activeFilterCard = "group flex w-fit min-h-10 items-stretch bg-surface shadow-sm transition-colors hover:bg-fill"
const activeFilterAccentBar = "flex w-1 shrink-0 bg-accent"
const activeFilterBody = "flex flex-wrap items-center gap-x-2 gap-y-1 px-2 py-1.5"
const activeFilterRels = "max-w-[16rem] truncate font-sans text-[10px] font-bold uppercase tracking-widest text-subtle"
const activeFilterName = "max-w-[12rem] truncate text-sm font-medium text-fg"
const activeFilterOp = "inline-flex w-fit items-center bg-accent-soft px-1.5 py-0.5 font-sans text-[10px] font-bold uppercase tracking-widest text-accent-soft-fg"
const activeFilterValue = "max-w-[12rem] truncate font-sans text-xs text-muted"
const activeFilterActions = "flex shrink-0 items-stretch"
const activeFilterActionBtn = ui.IconBtnClass + " !size-9 !rounded-none !border-y-0 !border-l-0 !border-r-0 !bg-transparent !shadow-none"
const activeFilterRemoveBtn = ui.DangerIconBtnClass + " !size-9 !rounded-none !border-y-0 !border-r-0 !bg-transparent !shadow-none hover:!bg-danger-soft hover:!text-danger-soft-fg"

/*
CFilterHooks is the app behavior the filter UI needs: its requests and its query schema, over the app's node,
relationship, field type and operator names (NN, R, FT, O). Start from the app's hooks.
*/
type CFilterHooks[NN, R query.Name, FT query.FieldType, O query.Operator] struct {
	// JS that requests the editor pane listing node's fields and relationships
	RequestRels func(args CFilterRelRequest[NN]) string
	// JS that requests the editor pane configuring one field
	RequestField func(args CFilterFieldRequest[NN, FT, O]) string
	// true for a relationship the editor doesn't offer
	HideRel func(rel query.Rel[NN, R]) bool
	// the values offered for an enum field in place of the field's own, ok false keeps the field's
	EnumValues func(node NN, field_name string) (values []string, ok bool)
	// the node at the end of a relationship path from root
	NodeAt func(root NN, rels []R) (query.Node[NN, R, FT], bool)
	// the fields the editor lists before opening it fetches the current ones
	StaticFields func(node query.Node[NN, R, FT]) []query.Field[FT]
	// true for a field the node doesn't declare, resolved by RequestField when edited
	IsDynamicField func(field_name string) bool
	// the operators offered for each field type. One must mean query.EQ: a field the editor opens starts with it
	ValidOps func() map[FT][]O
}

// AssertSet panics when a hook is unset or ValidOps offers no operator meaning query.EQ, so a hand-built
// CFilterHooks fails at the filter UI's entry, not deep in its render.
func (h CFilterHooks[NN, R, FT, O]) AssertSet() {
	errs.AssertInternal(h.RequestRels != nil && h.RequestField != nil && h.HideRel != nil && h.EnumValues != nil &&
		h.NodeAt != nil && h.StaticFields != nil && h.IsDynamicField != nil && h.ValidOps != nil,
		"CFilterHooks: every hook must be set, start from the app's hooks")
	errs.AssertInternal(len(opsMeaning(h.allValidOps(), query.EQ)) > 0, "CFilterHooks: ValidOps offers no EQ operator")
}

// allValidOps is every operator ValidOps offers, for any field type
func (h CFilterHooks[NN, R, FT, O]) allValidOps() []O {
	result := []O{}
	for _, ops := range h.ValidOps() {
		result = append(result, ops...)
	}
	return result
}

// opsMeaning is the operators of ops meaning any of want, once each, in want's order and then by name
func opsMeaning[O query.Operator](ops []O, want ...query.Op) []O {
	result := []O{}
	for _, w := range want {
		found := []O{}
		for _, op := range ops {
			if op.QueryOp() == w && !slices.Contains(found, op) {
				found = append(found, op)
			}
		}
		slices.SortFunc(found, func(a, b O) int { return strings.Compare(a.String(), b.String()) })
		result = append(result, found...)
	}
	return result
}

// opIsAnyJS is JS that's true when op_js is one of ops
func opIsAnyJS[O query.Operator](op_js string, ops []O) string {
	if len(ops) == 0 {
		return "false"
	}
	conds := make([]string, 0, len(ops))
	for _, op := range ops {
		conds = append(conds, op_js+" === "+ds.Lit(op).JS())
	}
	return "(" + strings.Join(conds, " || ") + ")"
}

type CFilterRelRequest[NN query.Name] struct {
	NodeName ds.Expr[NN]
	RootId   ds.Expr[string]
}

type CFilterFieldRequest[NN query.Name, FT query.FieldType, O query.Operator] struct {
	FieldType ds.Expr[FT]
	RootId    ds.Expr[string]
	Op        ds.Expr[O]
	Val       ds.Expr[string]
	NodeName  ds.Expr[NN]
	FieldName ds.Expr[string]
}

/*
filterSignals is the query signals the filter UI reads and sets, by path: the query signal's fields and the edited
filter's are named as pkg/query's Query and Filter are in JSON, which the app's query and filter mirror. A
collection's are filterSignals_New(ds.SignalNamespace(root_id)).
*/
type filterSignals[NN, R query.Name, O query.Operator] struct {
	AddingFilter ds.Signal[bool]
	FirstField   ds.Signal[string]
	Query        ds.Signal[query.Query[NN, R, O]]
	RootNodeName ds.Signal[NN]
	Filters      ds.Signal[[]query.Filter[R, O]]
	MatchesAny   ds.Signal[bool]
	NewFilter    newFilterSignals[R, O]
}

// newFilterSignals is the filter being edited's fields
type newFilterSignals[R query.Name, O query.Operator] struct {
	ds.Signal[query.Filter[R, O]]
	Id               ds.Signal[string]
	RelationshipPath ds.Signal[[]R]
	FieldName        ds.Signal[string]
	Op               ds.Signal[O]
	Value            ds.Signal[json.RawMessage]
}

// filterSignals_New is the filter UI's signals of the collection whose signals start with prefix (see QuerySignals_New)
func filterSignals_New[NN, R query.Name, O query.Operator](prefix string) filterSignals[NN, R, O] {
	q, f := queryPath(prefix), newFilterPath(prefix)
	return filterSignals[NN, R, O]{
		AddingFilter: ds.Signal[bool]{Path: addingFilterPath(prefix)},
		FirstField:   ds.Signal[string]{Path: firstFieldPath(prefix)},
		Query:        ds.Signal[query.Query[NN, R, O]]{Path: q},
		RootNodeName: ds.Signal[NN]{Path: q + ".root"},
		Filters:      ds.Signal[[]query.Filter[R, O]]{Path: q + ".filters"},
		MatchesAny:   ds.Signal[bool]{Path: q + ".matchesAny"},
		NewFilter: newFilterSignals[R, O]{
			Signal:           ds.Signal[query.Filter[R, O]]{Path: f},
			Id:               ds.Signal[string]{Path: f + ".id"},
			RelationshipPath: ds.Signal[[]R]{Path: f + ".r"},
			FieldName:        ds.Signal[string]{Path: f + ".f"},
			Op:               ds.Signal[O]{Path: f + ".o"},
			Value:            newFilterValueSignal(prefix),
		},
	}
}

// newFilterValueSignal is the edited filter's value (see filterSignals_New)
func newFilterValueSignal(prefix string) ds.Signal[json.RawMessage] {
	return ds.Signal[json.RawMessage]{Path: newFilterPath(prefix) + ".v"}
}

func CloseAddNewFilter[R query.Name, O query.Operator](
	adding_filter_sig ds.Signal[bool],
	new_filter_sig ds.Signal[query.Filter[R, O]],
) string {
	return ui.Fstr(`
		{{addingFilter}}=false
		{{newFilter}}={{blankFilter}}
		`,
		map[string]string{
			"addingFilter": adding_filter_sig.JS(),
			"newFilter":    new_filter_sig.JS(),
			"blankFilter": ds.Lit(
				query.Filter[R, O]{RelationshipPath: []R{}},
			).JS(),
		},
	)
}

// CollectionFilters is a collection's filter controls: add filter, match any or all, the active filters and the
// editor panel
func CollectionFilters[Q Query[NN, R, O], F, QS, FS, C any, NN, R query.Name, FT query.FieldType, O query.Operator](
	ctx CRenderCtx[Q, F, QS, FS, query.Node[NN, R, FT], CFilterHooks[NN, R, FT, O], C],
) Node {
	node := ctx.QueryNode
	id := ctx.Hids[CID_FILTERS]
	root_id := ctx.Hids[CID_ROOT]
	test_ids := ctx.Tids
	filters := ctx.Query.Engine().Filters
	S := filterSignals_New[NN, R, O](ctx.QS.Signal.Path)
	adding_filter := S.AddingFilter
	new_filter := S.NewFilter
	query_filters := S.Filters
	query_matches_any := S.MatchesAny
	ids := ctx.Hids
	hooks := ctx.FilterHooks
	hooks.AssertSet()
	get_rels := hooks.RequestRels(CFilterRelRequest[NN]{
		NodeName: ds.Lit(node.NodeName),
		RootId:   ds.Lit(root_id),
	})
	common := map[string]string{
		"addingFilter":       adding_filter.JS(),
		"requestRels":        get_rels,
		"closeFilterPanelJS": CloseAddNewFilter(adding_filter, new_filter.Signal),
		"runQuery":           CRunQueryAll(S.Query, ids[CID_CONTENTBODY]).JS(),
	}
	events := struct {
		onClickOpenFilterPanel           Node
		onClickCloseFilterPanel          Node
		showWhenFilterPanelClosed        Node
		showWhenFilterPanelOpen          Node
		showWhenFiltersActive            Node
		showWhenFiltersOrFilterPanelOpen Node
		onEscCloseFilterPanel            Node
	}{
		onClickOpenFilterPanel: Data("on:click", ui.Fstr(`
			{{addingFilter}}=true
			{{requestRels}}
			`, common,
		)),
		onClickCloseFilterPanel:   Data("on:click", common["closeFilterPanelJS"]),
		showWhenFilterPanelClosed: Data("show", "!"+adding_filter.JS()),
		showWhenFilterPanelOpen:   Group{Data("show", adding_filter.JS()), Style("display: none")},
		showWhenFiltersActive: Group{
			Data("show", query_filters.JS()+".length>0"),
			If(len(filters) == 0, Style("display: none")),
		},
		showWhenFiltersOrFilterPanelOpen: Group{
			Data("show", query_filters.JS()+".length>0 || "+adding_filter.JS()),
			If(len(filters) == 0, Style("display: none")),
		},
		onEscCloseFilterPanel: Data("on:keydown__window", ui.Fstr(`
			if (evt.key=='Escape') {
				{{closeFilterPanelJS}}
			}
			`, common,
		)),
	}

	build_filter_match_btn := func(
		adding_filter ds.Signal[bool],
		query_matches_any ds.Signal[bool],
		matches_any bool,
	) Node {
		modifier := "!"
		if !matches_any {
			modifier = ""
		}
		common := map[string]string{
			"mod": modifier, "matchesAny": query_matches_any.JS(),
			"addingFilter":  adding_filter.JS(),
			"matchesAnySig": query_matches_any.JS(),
			"buttonVal":     strconv.FormatBool(matches_any),
			"runQuery":      common["runQuery"],
		}
		_events := struct {
			onClickChangeMatchesAny   Node
			onStateChangesDoClsStyles Node
		}{
			onClickChangeMatchesAny: Data("on:click", ui.Fstr(`
				if ({{addingFilter}}) return
				{{matchesAnySig}}={{buttonVal}}
				{{runQuery}}
			`, common)),
			onStateChangesDoClsStyles: Data("class", ui.Fstr(`{
					'!opacity-20': {{addingFilter}},
					'!bg-fg !text-bg !hover:opacity-90': !{{mod}}{{matchesAny}} && !{{addingFilter}},
					'!hover:bg-fill !hover:text-fg': {{mod}}{{matchesAny}} && !{{addingFilter}},
					'!cursor-not-allowed !opacity-50': {{addingFilter}},
				}`,
				common,
			)),
		}
		return Button(
			Data("testid", test_ids.FilterMatchAny),
			Class(filterBaseBtn),
			_events.onStateChangesDoClsStyles,
			_events.onClickChangeMatchesAny,
			If(!matches_any, Span(Text("ALL"))),
			If(matches_any, Span(Text("ANY"))),
		)
	}
	// The root is display:contents so the controls, the active filters and the editor
	// panel are all flex items of whatever controls row this collection renders into.
	// That is what lets the panel claim its own full-width line below the row.
	return Div(
		ID(id),
		Class("contents"),
		Div(
			Class("flex flex-wrap items-center gap-2"),
			Button(
				Data("testid", test_ids.AddFilter),
				events.onClickOpenFilterPanel,
				events.showWhenFilterPanelClosed,
				Class(ui.IconBtnClass+" !ml-1 !p-2"),
				Title("Add filter"),
				Aria("label", "Add filter"),
				lucide.ListFilterPlus(Class("h-4 w-4")),
			),
			Button(
				Data("testid", test_ids.CancelFilter),
				events.onClickCloseFilterPanel,
				events.showWhenFilterPanelOpen,
				Class(filterBtn+" !ml-1 !py-2"),
				Text("Cancel (Esc)"),
			),
			Div(
				Class("flex gap-2 items-center"),
				events.showWhenFiltersOrFilterPanelOpen,
				build_filter_match_btn(adding_filter, query_matches_any, true),
				build_filter_match_btn(adding_filter, query_matches_any, false),
			),
		),
		Div(
			ID(ids[CID_FILTERACTIVEFILTERS]),
			Class(activeFilterList),
			events.showWhenFiltersActive,
			Map(filters, func(f query.Filter[R, O]) Node {
				return collectionBuildActiveFilter(
					hooks, root_id, test_ids, node, f, new_filter, adding_filter, query_filters, S.Query,
				)
			}),
		),
		Div(
			Class("order-2 w-full basis-full border-t border-border pt-3"),
			events.showWhenFilterPanelOpen,
			events.onEscCloseFilterPanel,
			// Opening the editor fetches current custom-field metadata through the RequestRels hook.
			CollectionFilterEditorNode(hooks, root_id, test_ids, node, hooks.StaticFields(node)),
		),
	)
}

func collectionBuildActiveFilter[NN, R query.Name, FT query.FieldType, O query.Operator](
	hooks CFilterHooks[NN, R, FT, O],
	root_id string,
	testIDs CollectionTestIDs,
	node query.Node[NN, R, FT],
	f query.Filter[R, O],
	new_filter newFilterSignals[R, O],
	adding_filter ds.Signal[bool],
	query_filters ds.Signal[[]query.Filter[R, O]],
	query_sig ds.Signal[query.Query[NN, R, O]],
) Node {
	root_node_name := node.NodeName
	rel_breadcrumbs_str := root_node_name.String()
	rel_path := make([]string, 0, len(f.RelationshipPath))
	for _, r := range f.RelationshipPath {
		rel_path = append(rel_path, r.String())
	}
	if len(rel_path) > 0 {
		rel_breadcrumbs_str = strings.Join(rel_path, " : ")
	}
	q, ok := hooks.NodeAt(root_node_name, f.RelationshipPath)
	if !ok {
		log.Printf("warning couldn't find query node from rel path. root: %s rels: %v", root_node_name, f.RelationshipPath)
		return nil
	}
	field, ok := q.Field(f.FieldName)
	if !ok {
		if !hooks.IsDynamicField(f.FieldName) {
			log.Printf("warning couldn't find field type from name. name: %s node: %s", f.FieldName, q.NodeName)
			return nil
		}
		// The field handler resolves its current type and options when edited.
		field = query.Field[FT]{FieldName: f.FieldName}
	}

	common := map[string]string{
		"queryFilters": query_filters.JS(),
		"filterId":     f.Id,
		"addingFilter": adding_filter.JS(),
		"newFilter":    new_filter.JS(),
		"runQuery":     CRunQueryAll(query_sig, GetCollectionIds(root_id)[CID_CONTENTBODY]).JS(),
		"requestFieldFilters": hooks.RequestField(CFilterFieldRequest[NN, FT, O]{
			FieldType: ds.Lit(field.Type),
			RootId:    ds.Lit(root_id),
			Op:        new_filter.Op.Expr(),
			Val:       ds.Lit(f.StringValue()),
			// q, not node: the field lives on the node at the end of the relationship path
			NodeName:  ds.Lit(q.NodeName),
			FieldName: ds.Lit(field.FieldName),
		}),
	}
	events := struct {
		onClickEditFilter   Node
		onClickRemoveFilter Node
	}{
		onClickEditFilter: Data("on:click", ui.Fstr(`
			{{newFilter}}={{queryFilters}}.find(u => u.id == '{{filterId}}')
			{{addingFilter}}=true
			{{requestFieldFilters}}
		`, common)),
		onClickRemoveFilter: Data("on:click", ui.Fstr(`
			{{queryFilters}} = {{queryFilters}}.filter(o => o.id != '{{filterId}}')
			{{runQuery}}
			`, common,
		)),
	}

	return Div(
		Data("testid", testIDs.ActiveFilter),
		Data("filter-field", f.FieldName),
		Class(activeFilterCard),
		Div(
			Class(activeFilterAccentBar),
		),
		Div(
			Class(activeFilterBody),
			Span(Class(activeFilterRels), Text(rel_breadcrumbs_str)),
			Span(Class(activeFilterName), Text(f.FieldName)),
			Span(
				Class(activeFilterOp),
				Text(f.Op.String()),
			),
			Span(Class(activeFilterValue), Text(f.StringValue())),
		),
		Div(
			Class(activeFilterActions),
			Button(
				Data("testid", testIDs.EditFilter),
				Type("button"),
				Title("Edit filter"),
				Aria("label", "Edit filter"),
				Class(activeFilterActionBtn),
				events.onClickEditFilter,
				lucide.Pencil(Class("h-4 w-4")),
			),
			Button(
				Data("testid", testIDs.RemoveFilter),
				Type("button"),
				Title("Remove filter"),
				Aria("label", "Remove filter"),
				Class(activeFilterRemoveBtn),
				events.onClickRemoveFilter,
				lucide.X(Class("h-4 w-4")),
			),
		),
	)
}

// NOTE: CollectionFilterEditorNode and CollectionFilterEditorField also have their own routes+handlers
func CollectionFilterEditorNode[NN, R query.Name, FT query.FieldType, O query.Operator](
	hooks CFilterHooks[NN, R, FT, O],
	root_id string,
	test_ids CollectionTestIDs,
	node query.Node[NN, R, FT],
	fields []query.Field[FT],
) Node {
	hooks.AssertSet()
	ids := GetCollectionIds(root_id)
	S := filterSignals_New[NN, R, O](ds.SignalNamespace(root_id))
	eq := opsMeaning(hooks.allValidOps(), query.EQ)[0]
	common := map[string]string{
		"root":          S.RootNodeName.Expr().JS(),
		"newFilterRels": S.NewFilter.RelationshipPath.Expr().JS(),
	}
	events := struct {
		bindRelBreadcrumbs Node
	}{
		bindRelBreadcrumbs: Data("text", ui.Fstr(`
			({{newFilterRels}} || []).length > 0
				? ({{newFilterRels}} || []).reduce((acc, curr) => {return acc + ' : ' + curr})
				: {{root}}
			`, common,
		)),
	}
	i := 0
	return Div(
		ID(ids[CID_FILTEREDITORPANE]),
		Data("testid", test_ids.FilterFieldPicker),
		Class("mt-1 bg-surface shadow-sm"),
		Div(Class("flex min-h-9 items-center gap-3 bg-accent-soft px-3 py-2 font-sans text-xs tracking-widest"),
			Span(Class("font-bold text-accent-soft-fg"), Text("ADD FILTER")),
		),
		Div(
			Class("flex flex-col gap-3 p-3 pt-1"),
			Div(
				Class("flex flex-wrap items-center gap-1 text-subtle"),
				events.bindRelBreadcrumbs,
			),
			Span(Class("font-sans text-xs font-bold uppercase tracking-widest text-subtle"), Text("Fields")),
			Div(
				Class("grid grid-cols-[repeat(auto-fill,minmax(220px,1fr))] gap-1.5"),
				Map(fields, func(f query.Field[FT]) Node {
					i++
					common := map[string]string{
						"newFilterField": S.NewFilter.FieldName.Expr().JS(),
						"fieldName":      f.FieldName,
						"requestFieldFilters": hooks.RequestField(CFilterFieldRequest[NN, FT, O]{
							FieldType: ds.Lit(f.Type),
							RootId:    ds.Lit(root_id),
							Op:        ds.Lit(eq),
							NodeName:  ds.Lit(node.NodeName),
							FieldName: ds.Lit(f.FieldName),
						}),
					}
					events := struct {
						onClickField Node
					}{
						onClickField: Data("on:click", ui.Fstr(`
							{{newFilterField}}='{{fieldName}}'
							{{requestFieldFilters}}
							`, common,
						)),
					}
					return Button(
						Data("testid", test_ids.FilterFieldOption),
						Data("field-name", f.FieldName),
						events.onClickField,
						If(i == 1, Data("init", "setTimeout(() => el.focus(), 0)")),
						If(i == 1, Data("ref", S.FirstField.Name().JS())),
						Type("button"),
						Class(filterPickerBtn),
						lucide.Diamond(Class("h-4 w-4 shrink-0 text-accent")),
						Span(Class("flex-1 text-left text-sm"), Text(f.DisplayName)),
						Span(Class("font-sans text-xs uppercase tracking-wider text-muted"), Text(f.Type.String())),
					)
				}),
			),
		),
		Div(
			Class("flex flex-col gap-3 p-3"),
			Span(Class("font-sans text-xs font-bold uppercase tracking-widest text-subtle"), Text("Relationships")),
			Div(
				Class("grid grid-cols-[repeat(auto-fill,minmax(220px,1fr))] gap-1.5"),
				Map(node.Relationships, func(rel query.Rel[NN, R]) Node {
					if hooks.HideRel(rel) {
						return nil
					}
					common := map[string]string{
						"newFilterRels": S.NewFilter.RelationshipPath.Expr().JS(),
						"rel":           ds.Lit(rel.RelName).JS(),
						"requestRels": hooks.RequestRels(CFilterRelRequest[NN]{
							NodeName: ds.Lit(rel.NodeName),
							RootId:   ds.Lit(root_id),
						}),
					}
					events := struct {
						onClickRelationship Node
					}{
						onClickRelationship: Data("on:click", ui.Fstr(`
							{{newFilterRels}}.push({{rel}})
							{{requestRels}}
							`, common,
						)),
					}
					return Button(
						Data("testid", test_ids.FilterRelOption),
						events.onClickRelationship,
						Class(filterPickerBtn),
						lucide.CornerDownRight(Class("h-4 w-4 shrink-0 text-accent")),
						Span(Class("flex-1 text-left text-sm"), Text(rel.DisplayName)),
						Span(
							Class("font-sans text-xs uppercase tracking-wider text-muted"),
							Text(rel.NodeName.String()),
						),
					)
				}),
			),
		),
	)
}

type CollectionFilterEditorFieldInput[NN, R query.Name, FT query.FieldType, O query.Operator] struct {
	Hooks      CFilterHooks[NN, R, FT, O]
	EnumValues []string
	Operators  []O
	DateOnly   bool
	FieldType  FT     `json:"fieldType"`
	Op         O      `json:"op"`
	Value      string `json:"val"`
	RootId     string `json:"rootId"`
	NodeName   NN     `json:"nodeName"`
	FieldName  string `json:"fieldName"`
}

// NOTE: CollectionFilterEditorField is builded exclusively through its own endpoint
func CollectionFilterEditorField[NN, R query.Name, FT query.FieldType, O query.Operator](
	input CollectionFilterEditorFieldInput[NN, R, FT, O],
) Node {
	input.Hooks.AssertSet()
	if values, ok := input.Hooks.EnumValues(input.NodeName, input.FieldName); ok {
		input.EnumValues = values
	}
	ids := GetCollectionIds(input.RootId)
	test_ids := GetCollectionTestIDs(input.RootId)
	S := filterSignals_New[NN, R, O](ds.SignalNamespace(input.RootId))
	valid_ops := input.Hooks.ValidOps()
	ops, ok := valid_ops[input.FieldType]
	if len(input.Operators) > 0 {
		ops, ok = input.Operators, true
	}
	if !ok {
		return Div(
			ID(ids[CID_FILTEREDITORPANE]),
			Text("Not a valid field type"),
		)
	}
	valueSignal := S.NewFilter.Value.JS()
	opSignal := S.NewFilter.Op.JS()
	// every operator the op signal can hold here: the edited filter's, the ones offered, and any ValidOps offers
	held_ops := append(append(input.Hooks.allValidOps(), ops...), input.Op)
	isList := opIsAnyJS(opSignal, opsMeaning(held_ops, query.IN, query.NOTIN))
	isNull := opIsAnyJS(opSignal, opsMeaning(held_ops, query.ISNULL, query.ISNOTNULL))
	common := map[string]string{
		"queryFilters": S.Filters.JS(),
		"newFilterId":  S.NewFilter.Id.JS(),
		"newFilter":    S.NewFilter.JS(),
		"fieldName":    S.NewFilter.FieldName.Expr().JS(),
		"newFilterOp":  S.NewFilter.Op.JS(),
		"closeFilter": ui.Fstr(`
			{{closeFilter}}
			{{resetFilterEditor}}
			`, map[string]string{
			"closeFilter": CloseAddNewFilter(S.AddingFilter, S.NewFilter.Signal),
			"resetFilterEditor": input.Hooks.RequestRels(CFilterRelRequest[NN]{
				NodeName: S.RootNodeName.Expr(),
				RootId:   ds.Lit(input.RootId),
			}),
		}),
		"runQuery": CRunQueryAll(S.Query, ids[CID_CONTENTBODY]).JS(),
	}
	events := struct {
		bindNewFilterFieldName Node
		onSubmitFilter         Node
		onClickCloseAddFilter  Node
	}{
		bindNewFilterFieldName: Data("text", common["fieldName"]),
		onSubmitFilter: Data("on:submit", ui.Fstr(`
			evt.preventDefault()
			if (!{{newFilterId}}) {{newFilterId}} = crypto.randomUUID()
			{{queryFilters}} = [...{{queryFilters}}.filter(u => u.id != {{newFilterId}}), {{newFilter}}]
			{{closeFilter}}
			{{runQuery}}
			`, common,
		)),
		onClickCloseAddFilter: Data("on:click", common["closeFilter"]),
	}
	return Div(
		ID(ids[CID_FILTEREDITORPANE]),
		Data("effect", "if ("+isList+" && !Array.isArray("+valueSignal+")) { "+valueSignal+" = "+valueSignal+" ? ["+valueSignal+"] : [] } else if (!"+isList+" && Array.isArray("+valueSignal+")) { "+valueSignal+" = "+valueSignal+"[0] || '' }"),
		Data("testid", test_ids.FilterEditorPane),
		Class("mt-1 bg-surface shadow-sm"),
		Div(Class("flex min-h-9 items-center gap-3 bg-accent-soft px-3 py-2 font-sans text-xs tracking-widest"),
			Span(Class("font-bold text-accent-soft-fg"), Text("CONFIGURE FILTER")),
			Span(
				Class("text-subtle"),
				events.bindNewFilterFieldName,
			),
		),

		Form(
			Attr("novalidate"),
			ID(ids[CID_FILTEREDITORFORM]),
			Data("testid", test_ids.FilterEditorForm),
			events.onSubmitFilter,
			Div(
				Class("grid grid-cols-[repeat(auto-fit,minmax(180px,1fr))] gap-2.5 p-3"),
				func() Node {
					pickerID := "_" + input.RootId + "FilterOpPicker"
					pickerTids := GetPickerTestIDs(input.RootId + "FilterOp")
					options := make([]ui.FixedListPickerOption[O], 0, len(ops))
					for _, op := range ops {
						options = append(options, ui.FixedListPickerOption[O]{
							Value: op,
							Label: op.String(),
						})
					}
					return ui.FixedListPickerClientSide(ui.FixedListPickerClientSideProps[O]{
						ID:        pickerID,
						TestIDs:   pickerTids,
						Label:     "Operator",
						Selected:  S.NewFilter.Op,
						Autofocus: true,
						InitialContent: Span(
							Data("text", S.NewFilter.Op.JS()),
						),
						Options: options,
					})
				}(),
				Div(Data("show", "!"+isList+" && !"+isNull),
					CollectionFilterEditorFilterValue(FilterEditorFilterValueInput[FT]{
						RootId: input.RootId, Val: input.Value, Type: input.FieldType, EnumValues: input.EnumValues, DateOnly: input.DateOnly,
					}),
				),
				Div(Data("show", isList), Class("flex flex-col gap-1.5"),
					Span(Class("text-sm text-muted"), Text("Values")),
					func() Node {
						if input.FieldType.QueryKind() == query.ENUM {
							return Div(Class("flex flex-wrap gap-3"),
								Map(input.EnumValues, func(value string) Node {
									literal := ds.Lit(value).JS()
									return Label(Class("flex items-center gap-2"), Input(
										Type("checkbox"), Data("filter-option", value),
										Data("attr:checked", "Array.isArray("+valueSignal+") && "+valueSignal+".includes("+literal+")"),
										Data("on:change", valueSignal+" = evt.target.checked ? [...(Array.isArray("+valueSignal+") ? "+valueSignal+" : []), "+literal+"] : "+valueSignal+".filter(v => v !== "+literal+")"),
									), Text(value))
								}),
							)
						}
						return Textarea(Class(filterFieldControl+" !h-24"), Placeholder("One value per line"),
							Data("effect", "if (document.activeElement !== el && Array.isArray("+valueSignal+")) { const text = "+valueSignal+".join(String.fromCharCode(10)); if (el.value !== text) el.value = text }"),
							Data("on:input", valueSignal+" = evt.target.value.split(String.fromCharCode(10)).filter(v => v !== '')"),
						)
					}(),
				),
			),
			Div(
				Class("flex justify-end gap-2 p-3 pt-0"),
				Button(
					Data("testid", test_ids.FilterCancel),
					Type("button"),
					events.onClickCloseAddFilter,
					Class(filterBtn),
					Text("Cancel"),
				),
				Button(
					Data("testid", test_ids.FilterSave),
					Class(ui.CompactPrimaryActionBtn+" font-sans font-bold uppercase tracking-wider"),
					Type("submit"),
					Text("Save Filter"),
				),
			),
		),
	)
}

type FilterEditorFilterValueInput[FT query.FieldType] struct {
	DateOnly bool
	RootId   string
	Op       string
	Val      string
	Type     FT
	// the options offered for a query.ENUM field
	EnumValues []string
}

func CollectionFilterEditorFilterValue[FT query.FieldType](input FilterEditorFilterValueInput[FT]) Node {
	ids := GetCollectionIds(input.RootId)
	test_ids := GetCollectionTestIDs(input.RootId)
	new_filter_value := newFilterValueSignal(ds.SignalNamespace(input.RootId))
	common := map[string]string{
		"newFilterValue": new_filter_value.JS(),
	}
	events := struct {
		onInputSyncToNewFilterVal Node
	}{
		onInputSyncToNewFilterVal: Data("on:input", ui.Fstr(
			"{{newFilterValue}}=evt.target.value", common,
		)),
	}

	switch input.Type.QueryKind() {
	case query.BOOL:
		pickerID := "_" + input.RootId + "FilterBoolValuePicker"
		pickerTids := GetPickerTestIDs(input.RootId + "FilterBoolValue")
		initialValue := input.Val
		if initialValue == "" {
			initialValue = "Choose value"
		}
		return ui.FixedListPickerClientSide(ui.FixedListPickerClientSideProps[string]{
			ID:       pickerID,
			TestIDs:  pickerTids,
			Label:    "Value",
			Selected: new_filter_value.ToStringSignal(),
			InitialContent: Span(
				Data("text", ui.Fstr(
					"{{newFilterValue}} || {{placeholder}}",
					map[string]string{
						"newFilterValue": new_filter_value.JS(),
						"placeholder":    ds.Lit(initialValue).JS(),
					},
				)),
			),
			Options: []ui.FixedListPickerOption[string]{
				{Value: "true", Label: "true"},
				{Value: "false", Label: "false"},
			},
		})
	case query.NUMBER:
		return Label(
			Class("flex flex-col gap-1.5"),
			Span(Class("font-sans text-xs font-bold uppercase tracking-widest text-subtle"), Text("Value")),
			Input(AutoComplete("off"), Type("number"), Required(), Name("fieldTextInput"), Placeholder("Enter number..."),
				ID(ids[CID_FILTERNUMPICKER]),
				Data("testid", test_ids.FilterValueNumber),
				Value(input.Val),
				Class(filterFieldControl),
				events.onInputSyncToNewFilterVal,
			),
		)
	case query.DATE:
		inputType := "datetime-local"
		if input.DateOnly {
			inputType = "date"
		}
		return Label(
			Class("flex flex-col gap-1.5"),
			Span(Class("font-sans text-xs font-bold uppercase tracking-widest text-subtle"), Text("Value")),
			Input(AutoComplete("off"), Type(inputType), Required(), Name("fieldTextInput"), Placeholder("Enter date..."),
				ID(ids[CID_FILTERDATEPICKER]),
				Data("testid", test_ids.FilterValueDate),
				Value(input.Val),
				Class(filterFieldControl),
				events.onInputSyncToNewFilterVal,
			),
		)
	case query.ENUM:
		// A picker with no options is worse than a text box, so fall through to the free text input below.
		// This is reachable from a payload naming a field that doesn't exist, so it can't assert; a query
		// node that really declares an enum field without values is caught by TestEnumQueryFieldsHaveValues.
		if len(input.EnumValues) == 0 {
			break
		}
		pickerID := "_" + input.RootId + "FilterEnumValuePicker"
		pickerTids := GetPickerTestIDs(input.RootId + "FilterEnumValue")
		initialValue := input.Val
		if initialValue == "" {
			initialValue = "Choose value"
		}
		options := make([]ui.FixedListPickerOption[string], 0, len(input.EnumValues))
		for _, value := range input.EnumValues {
			options = append(options, ui.FixedListPickerOption[string]{Value: value, Label: ui.SnakeToDisplay(value)})
		}
		return ui.FixedListPickerClientSide(ui.FixedListPickerClientSideProps[string]{
			ID:       pickerID,
			TestIDs:  pickerTids,
			Label:    "Value",
			Selected: new_filter_value.ToStringSignal(),
			InitialContent: Span(
				Data("text", ui.Fstr(
					"{{newFilterValue}} || {{placeholder}}",
					map[string]string{
						"newFilterValue": new_filter_value.JS(),
						"placeholder":    ds.Lit(initialValue).JS(),
					},
				)),
			),
			Options: options,
		})
	}

	return Label(
		Class("flex flex-col gap-1.5"),
		Span(Class("font-sans text-xs font-bold uppercase tracking-widest text-subtle"), Text("Value")),
		Input(
			ID(ids[CID_FILTERTEXTPICKER]),
			Data("testid", test_ids.FilterValueText),
			AutoComplete("off"), Type("text"), Required(), Name("fieldTextInput"), Placeholder("Enter text..."),
			Value(input.Val),
			Class(filterFieldControl),
			events.onInputSyncToNewFilterVal,
		),
	)
}
