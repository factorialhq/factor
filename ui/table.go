package ui

import . "maragu.dev/gomponents"

type TableColumn[T any] struct {
	Header   Node
	CellFunc func(T) Node
}
