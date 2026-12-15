/*
Package collection is the collection component for ui: one filtered, sorted, paginated set of rows built on query. It
doesn't render rows or controls itself: the app passes its own to Collection (render_controls and render_content).

It holds the enums that configure a collection: how it displays (CollectionDisplayMode), what a render
returns (CollectionRenderMode), and how rows are selected (CollectionSelectType). It also has the collection's signals
(CollectionSignals for row selection, and QuerySignals for the query control, generic over the app's query and filter
types), the HTML ids of its elements (GetCollectionIds) and its test ids (GetCollectionTestIDs), and its core: the
input a handler fills in (CollectionInput), the render context made from it (CollectionCtx_New, CRenderCtx), the
render entry point (Collection) and the requests that re-run its query (CRunQuery). Its content renders the rows as a
list (KItems), a grid of cards (KGallery) or a table (KGoldenTable), with features (KContentFeature) for pagination,
infinite scroll, selection and reordering. Its filter controls (CollectionFilters) and their editor panes
(CollectionFilterEditorNode, CollectionFilterEditorField) are generic over the app's node, relationship, field type and
operator names, and take the app's requests and schema lookups as CFilterHooks. On top of the core are the collection
pickers (CollectionPicker, StdCollectionPickerControls, PickerDropdownContentCollection, PickerFilterToggle), the search
bar (CQuerySearchBar) and CSV import (CImportCSV, ImportModal). And a page's saved-view menu (SavedViewMenu): open one of
the page's views, save the page as a new one, or update or favorite the open one, with the app's own writes and links
(SavedViewMenuProps).

The core is generic over the app's own types, which this package can't name:
  - Q is its query, which Engine makes pkg/query's (Query), and F its filter
  - QS and FS are the typed signals of the query's and the filter's fields (see QuerySignals)
  - N is a query node, which the context carries for the page's controls, e.g. the search placeholder and sort options
  - H is the filter UI's app behavior, which the context carries for the filter controls
  - C names which page a saved view belongs to (see CSavedViewActive)

The app says how to read them once, with NewApp, and wraps the core in aliases over its types.
*/
package collection
