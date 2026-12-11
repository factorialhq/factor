// Package uidefs describes the signals of pkg/ui's components, for pkg/signalgen. uisignals is generated from it: list a
// new def in gensignals, and after changing one run go generate ./pkg/ui/internal/uisignals. It holds only structs, so
// pkg/ui doesn't depend on the generator
package uidefs

import "github.com/google/uuid"

// ClickToEdit is ui.ClickToEdit's signals
type ClickToEdit struct {
	EditMode   bool   `json:"editMode" persist:"false"`
	DraftValue string `json:"draftValue" persist:"false"`
	Expanded   bool   `json:"expanded" persist:"false"`
}

// IconDropdownMenu is ui.IconDropdownMenu's signals
type IconDropdownMenu struct {
	IsOpen bool `json:"isOpen" persist:"false"`
}

// CollectionSignals is collection.CollectionSignals: a collection's row selection
type CollectionSignals struct {
	SelectedIds       []uuid.UUID `json:"selectedIds" persist:"false"`
	VisibleIds        []uuid.UUID `json:"visibleIds" persist:"false"`
	SelectionAnchorId string      `json:"selectionAnchorId" persist:"false"`
	// Computed
	AreAllSelected bool `json:"areAllSelected" persist:"false"`
}
