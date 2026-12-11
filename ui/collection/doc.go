/*
Package collection is the collection component for ui: one filtered, sorted, paginated set of rows shown as a list,
table, picker or kanban board, with selection and bulk actions, built on query.

So far it holds the enums that configure a collection: how it displays (CollectionDisplayMode), what a render
returns (CollectionRenderMode), and how rows are selected (CollectionSelectType). It also has the collection's signals
(CollectionSignals for row selection, and QuerySignals for the query control, generic over the app's query and filter
types), the HTML ids of its elements (GetCollectionIds) and its test ids (GetCollectionTestIDs).
*/
package collection
