package collection

// CollectionHtmlId names one of a collection's elements, whose HTML id GetCollectionIds gives
type CollectionHtmlId int

const (
	CID_ROOT CollectionHtmlId = iota
	CID_QUERYCONTROL
	CID_ROOTSIGNALS
	CID_QUERYCONTROLSIGNALS
	CID_NEWITEM
	CID_NEWITEMMODAL
	CID_BULKACTIONS
	CID_BULKACTIONSMODAL
	CID_IMPORTCSV
	CID_IMPORTCSVMODAL
	CID_SHAREURL
	CID_SWAPMODES
	CID_SEARCHBAR
	CID_FILTERS
	CID_FILTERACTIVEFILTERS
	CID_FILTEREDITORPANE
	CID_FILTEREDITORFORM
	CID_FILTEROPPICKER
	CID_FILTERBOOLPICKER
	CID_FILTERNUMPICKER
	CID_FILTERDATEPICKER
	CID_FILTERTEXTPICKER
	CID_SORTBY

	CID_CONTENT
	CID_CONTENTBODY
)

// GetCollectionIds is the HTML id of each of a collection's elements, for the collection whose ids start with root_prefix
func GetCollectionIds(root_prefix string) map[CollectionHtmlId]string {
	return map[CollectionHtmlId]string{
		CID_ROOT:                root_prefix,
		CID_QUERYCONTROL:        root_prefix + "QueryControl",
		CID_ROOTSIGNALS:         root_prefix + "Signals",
		CID_QUERYCONTROLSIGNALS: root_prefix + "QueryControlSignals",
		CID_NEWITEM:             root_prefix + "NewItem",
		CID_NEWITEMMODAL:        root_prefix + "NewItemModal",
		CID_BULKACTIONS:         root_prefix + "BulkActions",
		CID_BULKACTIONSMODAL:    root_prefix + "BulkActionsModal",
		CID_IMPORTCSV:           root_prefix + "ImportCSV",
		CID_IMPORTCSVMODAL:      root_prefix + "ImportCSVModal",
		CID_SHAREURL:            root_prefix + "ShareUrl",
		CID_SWAPMODES:           root_prefix + "SwapModes",
		CID_SEARCHBAR:           root_prefix + "SearchBar",
		CID_FILTERS:             root_prefix + "Filters",
		CID_FILTERACTIVEFILTERS: root_prefix + "FilterActiveFilters",
		CID_FILTEREDITORPANE:    root_prefix + "FilterEditorPane",
		CID_FILTEREDITORFORM:    root_prefix + "FilterEditorForm",
		CID_FILTEROPPICKER:      root_prefix + "FilterOpPicker",
		CID_FILTERBOOLPICKER:    root_prefix + "FilterBoolPicker",
		CID_FILTERNUMPICKER:     root_prefix + "FilterNumPicker",
		CID_FILTERDATEPICKER:    root_prefix + "FilterDatePicker",
		CID_FILTERTEXTPICKER:    root_prefix + "FilterTextPicker",
		CID_CONTENT:             root_prefix + "Content",
		CID_CONTENTBODY:         root_prefix + "ContentBody",
		CID_SORTBY:              root_prefix + "SortBy",
	}
}
