package collection

import (
	"cmp"
	"encoding/json"
	"slices"

	"github.com/factorialhq/factor/ds"
	"github.com/factorialhq/factor/errs"
	"github.com/factorialhq/factor/pagination"
	"github.com/factorialhq/factor/ui"

	"github.com/aarondl/opt/omit"
	"github.com/starfederation/datastar-go/datastar"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

type CollectionPickerProps struct {
	TestIDs               ui.PickerTestIDs
	ID                    string
	Label                 string
	InitialContent        Node
	InitialContentVariant ui.PickerInitialContentVariant
	KeepOpen              bool
	InitialContainerClass string
	InitialContainerAttrs Group
	DropdownDirection     ui.PickerDropdownDirection
	DropdownWidth         ui.PickerDropdownWidth
	Autofocus             bool
	Disabled              bool
	RequestRoute          string
	// Rows per page for multi-select pickers. Defaults to MultiSelectPickerPageSize; pass the
	// same value as PickerDropdownContentProps.PageSize.
	PageSize int
	// Defaults to max-h-96. Taller pickers also pass PickerDropdownContentProps.CandidateMaxHeightClass.
	DropdownHeightClass string
}

func (p CollectionPickerProps) CollectionRootID() string {
	return ui.PickerLayoutProps{ID: p.ID}.DropdownContentID() + "Root"
}

// CollectionPicker is a picker whose dropdown loads the collection at props.RequestRoute when it opens. app is the
// app's side of its collections (see NewApp), which builds the query the dropdown starts from.
func CollectionPicker[Q, F, QS, FS, N, H any](app App[Q, F, QS, FS, N, H], props CollectionPickerProps) Node {
	if props.RequestRoute == "" {
		panic("CollectionPickerProps must have a RequestRoute")
	}
	collectionRootID := props.CollectionRootID()
	renderMode := COLLECTION_RENDER_ALL
	patchMode := datastar.ElementPatchModeReplace
	var query Q
	if props.KeepOpen || props.InitialContentVariant == ui.PickerInitialVariantMulti {
		query = app.withPagination(query, pagination.Request{Next: omit.From(cmp.Or(props.PageSize, ui.MultiSelectPickerPageSize))})
	}
	loadURL := props.RequestRoute +
		(CollectionURLParams[Q]{
			Query:         &query,
			RootId:        collectionRootID,
			RenderMode:    &renderMode,
			PatchMode:     &patchMode,
			PatchTargetId: collectionRootID,
		}).RelativeURL()

	var labelContent Node
	if props.Label != "" {
		labelContent = Text(props.Label)
	}
	return ui.PickerLayout(ui.PickerLayoutProps{
		ID:                props.ID,
		TestID:            props.TestIDs.Picker,
		LabelInnerContent: labelContent,
		InitialContent: ui.PickerInitialContentProps{
			Node:                  props.InitialContent,
			Variant:               props.InitialContentVariant,
			Autofocus:             props.Autofocus,
			TestID:                props.TestIDs.PickerButton,
			InitialContainerClass: props.InitialContainerClass,
			InitialContainerAttrs: props.InitialContainerAttrs,
		},
		DropdownContent: ui.DropdownContentProps{
			Node:           Div(ID(collectionRootID)),
			Direction:      props.DropdownDirection,
			Width:          props.DropdownWidth,
			IgnoreMorph:    true,
			KeepOpen:       props.KeepOpen || props.InitialContentVariant == ui.PickerInitialVariantMulti,
			MaxHeightClass: props.DropdownHeightClass,
		},
		Disabled: props.Disabled,
		OpenURL:  loadURL,
	})
}

func StdCollectionPickerControls[Q, F, QS, FS, N, H, C any](
	ctx CRenderCtx[Q, F, QS, FS, N, H, C],
	requestRoute string,
	controls ...Node,
) Node {
	runQuery := CRunQueryRows(
		ctx.QS.QuerySignal(),
		requestRoute,
		datastar.ElementPatchModeReplace,
		ctx.Hids[CID_CONTENTBODY],
		true,
	)
	runQuery.RootId = ctx.Hids[CID_ROOT]
	return Div(
		Class("space-y-2 p-2"),
		Data("init", ui.Fstr(`setTimeout(() => {
			if (el.isConnected && el.closest('[popover]')?.matches(':popover-open')) {
				document.getElementById({{searchID}})?.focus()
			}
		}, 0)`, map[string]string{
			"searchID": ds.Lit(ctx.Hids[CID_SEARCHBAR]).JS(),
		})),
		CQuerySearchBar(
			ctx,
			runQuery,
		),
		Group(controls),
	)
}

func PickerDropdownContentCollection[Q, F, QS, FS, N, H, C any](
	ctx CRenderCtx[Q, F, QS, FS, N, H, C],
	props ui.PickerDropdownContentProps,
	requestRoute string,
) Node {
	props.CandidateBodyID = ctx.Hids[CID_CONTENTBODY]
	pageMode := datastar.ElementPatchModeAppend
	if ctx.app.pagination(ctx.Query).Next.GetOrZero() == cmp.Or(props.PageSize, ui.MultiSelectPickerPageSize) {
		pageMode = datastar.ElementPatchModeReplace
	}
	page_request := CRunQueryRows(
		ctx.QS.QuerySignal(),
		requestRoute,
		pageMode,
		ctx.Hids[CID_CONTENTBODY],
		false,
	)
	page_request.RootId = ctx.Hids[CID_ROOT]
	pageButton := func(cursor string, direction string, label string, enabled bool) Node {
		request := ""
		if enabled {
			request = ui.Fstr(`
				{{query}}.pagination.cursor = {{cursor}}
				{{query}}.pagination.direction = {{direction}}
				{{runQuery}}
			`, map[string]string{
				"query": ctx.QS.QuerySignal().JS(), "cursor": ds.Lit(cursor).JS(),
				"direction": ds.Lit(direction).JS(), "runQuery": page_request.JS(),
			})
		}
		return Button(Type("button"),
			Class("rounded px-2 py-1 text-xs font-medium hover:bg-fill disabled:cursor-not-allowed disabled:opacity-40"),
			If(!enabled, Attr("disabled")), If(request != "", Data("on:click", request)), Text(label))
	}
	if pageMode == datastar.ElementPatchModeReplace {
		props.CandidateTrailing = Div(
			Class("sticky bottom-0 flex justify-between border-t border-border bg-bg px-2 py-1"),
			pageButton(ctx.PreviousCursor, pagination.DirectionBackward, "Previous", ctx.HasPreviousPage && ctx.PreviousCursor != ""),
			pageButton(ctx.NextCursor, pagination.DirectionForward, "Next", ctx.HasNextPage && ctx.NextCursor != ""),
		)
	} else if ctx.NextCursor != "" {
		props.CandidateTrailing = Div(
			Class("h-px"),
			Data("on-intersect__once", ui.Fstr(`
				{{query}}.pagination.cursor = {{nextCursor}}
				{{runQuery}}
			`, map[string]string{
				"query":      ctx.QS.QuerySignal().JS(),
				"nextCursor": ds.Lit(ctx.NextCursor).JS(),
				"runQuery":   page_request.JS(),
			})),
		)
	}

	// Keep these three render shapes separate: outer morphing preserves focus on
	//   the search bar, but replacing the full picker does not.
	// If DS starts to preserve focus through replace patches or allows targeted
	// 	 morphs underneath data-ignore-morph marked elemnents then this will no longer be needed
	if ctx.RenderMode == COLLECTION_RENDER_ROWS &&
		ctx.PatchMode == datastar.ElementPatchModeAppend {
		return append(ui.PickerDropdownCandidateRows(props), props.CandidateTrailing)
	}
	if ctx.RenderMode == COLLECTION_RENDER_ROWS {
		return ui.PickerDropdownCandidateBody(props)
	}

	return ui.PickerDropdownContent(props)
}

/*
PickerFilterToggle is a switch in a collection picker's controls that adds filter to the picker's query, or takes it off
by its id, then lists from the first page. The filter rides in the query, so search and the next pages keep it.
*/
func PickerFilterToggle[Q, F, QS, FS, N, H, C any](ctx CRenderCtx[Q, F, QS, FS, N, H, C], requestRoute string, label string, filter F) Node {
	runQuery := CRunQueryRows(ctx.QS.QuerySignal(), requestRoute, datastar.ElementPatchModeReplace, ctx.Hids[CID_CONTENTBODY], true)
	runQuery.RootId = ctx.Hids[CID_ROOT]
	filterId := ctx.app.filterId(filter)
	filterJSON, err := json.Marshal(filter)
	errs.AssertErrInternal(err, "could not encode the picker's filter")
	return ui.ToggleSwitch(ui.ToggleSwitchProps{
		ID:      ctx.Hids[CID_ROOT] + ds.SafeNamespace(filterId),
		Label:   label,
		Checked: slices.Contains(ctx.app.filterIds(ctx.Query), filterId),
		OnChange: ui.Fstr(`{{query}}.filters = ({{query}}.filters || []).filter(f => f.id !== {{id}})
			if (evt.target.checked) {{query}}.filters = [...{{query}}.filters, {{filter}}]
			{{run}}`, map[string]string{
			"query":  ctx.QS.QuerySignal().JS(),
			"id":     ds.Lit(filterId).JS(),
			"filter": string(filterJSON),
			"run":    runQuery.JS(),
		}),
	})
}
