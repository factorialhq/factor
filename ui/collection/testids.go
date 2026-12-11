package collection

import (
	"github.com/factorialhq/factor/ui"
	"strings"
)

type CollectionTestIDs struct {
	NewItem            string
	NewItemButton      string
	FormModalForm      string
	FormModalSubmit    string
	BulkActions        string
	BulkActionsPanel   string
	BulkActionsButton  string
	BulkActionItem     string
	BulkActionsClose   string
	ImportCSV          string
	ImportCSVButton    string
	ImportCSVFileInput string
	ShareURL           string
	SwapModes          string
	SearchBar          string
	SortBy             string
	Content            string
	ContentBody        string
	Row                string
	SelectAll          string
	RowSelect          string
	AddFilter          string
	CancelFilter       string
	FilterMatchAny     string
	ActiveFilter       string
	EditFilter         string
	RemoveFilter       string
	FilterEditorPane   string
	FilterFieldPicker  string
	FilterFieldOption  string
	FilterRelOption    string
	FilterEditorForm   string
	FilterValueText    string
	FilterValueNumber  string
	FilterValueDate    string
	FilterValueBool    string
	FilterSave         string
	FilterCancel       string
}

func GetCollectionTestIDs(namespace string) CollectionTestIDs {
	return CollectionTestIDs{
		NewItem:            namespace + "NewItem",
		NewItemButton:      namespace + "NewItemButton",
		FormModalForm:      namespace + "FormModalForm",
		FormModalSubmit:    namespace + "FormModalSubmit",
		BulkActions:        namespace + "BulkActions",
		BulkActionsPanel:   namespace + "BulkActionsPanel",
		BulkActionsButton:  namespace + "BulkActionsButton",
		BulkActionItem:     namespace + "BulkActionItem",
		BulkActionsClose:   namespace + "BulkActionsClose",
		ImportCSV:          namespace + "ImportCSV",
		ImportCSVButton:    namespace + "ImportCSVButton",
		ImportCSVFileInput: namespace + "ImportCSVFileInput",
		ShareURL:           namespace + "ShareURL",
		SwapModes:          namespace + "SwapModes",
		SearchBar:          namespace + "SearchBar",
		SortBy:             namespace + "SortBy",
		Content:            namespace + "Content",
		ContentBody:        namespace + "ContentBody",
		Row:                namespace + "Row",
		SelectAll:          namespace + "SelectAll",
		RowSelect:          namespace + "RowSelect",
		AddFilter:          namespace + "AddFilter",
		CancelFilter:       namespace + "CancelFilter",
		FilterMatchAny:     namespace + "FilterMatchAny",
		ActiveFilter:       namespace + "ActiveFilter",
		EditFilter:         namespace + "EditFilter",
		RemoveFilter:       namespace + "RemoveFilter",
		FilterEditorPane:   namespace + "FilterEditorPane",
		FilterFieldPicker:  namespace + "FilterFieldPicker",
		FilterFieldOption:  namespace + "FilterFieldOption",
		FilterRelOption:    namespace + "FilterRelOption",
		FilterEditorForm:   namespace + "FilterEditorForm",
		FilterValueText:    namespace + "FilterValueText",
		FilterValueNumber:  namespace + "FilterValueNumber",
		FilterValueDate:    namespace + "FilterValueDate",
		FilterValueBool:    namespace + "FilterValueBool",
		FilterSave:         namespace + "FilterSave",
		FilterCancel:       namespace + "FilterCancel",
	}
}

func GetPickerTestIDs(namespace string) ui.PickerTestIDs {
	namespace = strings.TrimLeft(namespace, "_")
	return ui.PickerTestIDs{
		Picker:       namespace + "Picker",
		PickerButton: namespace + "PickerButton",
		PickerOption: namespace + "PickerOption",
	}
}

// the form modal's test ids among these
func (ids CollectionTestIDs) FormModal() ui.FormModalTestIDs {
	return ui.FormModalTestIDs{Form: ids.FormModalForm, Submit: ids.FormModalSubmit}
}
