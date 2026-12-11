package collection

type CollectionDisplayMode int

//go:generate go run github.com/dmarkham/enumer -type=CollectionDisplayMode -json -text -typederrors -trimprefix=COLLECTION_DISPLAY_ -transform=lower

const (
	COLLECTION_DISPLAY_LIST CollectionDisplayMode = iota
	COLLECTION_DISPLAY_TABLE
	COLLECTION_DISPLAY_PICKER
	COLLECTION_DISPLAY_KANBAN
)

type CollectionRenderMode int

//go:generate go run github.com/dmarkham/enumer -type=CollectionRenderMode -json -text -typederrors -trimprefix=COLLECTION_RENDER_ -transform=lower

const (
	COLLECTION_RENDER_ALL CollectionRenderMode = iota
	COLLECTION_RENDER_ROWS
)

type CollectionSelectType int

//go:generate go run github.com/dmarkham/enumer -type=CollectionSelectType -json -text -typederrors -trimprefix=COLLECTION_SELECT_ -transform=lower

const (
	COLLECTION_SELECT_MULTI_WITH_SELECTALL CollectionSelectType = iota
	COLLECTION_SELECT_MULTI_WITHOUT_SELECTALL
	COLLECTION_SELECT_SINGLE
	COLLECTION_SELECT_OFF // can't select anything (read only)
)
