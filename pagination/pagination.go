// Package pagination contains transport contracts shared by independent data packages.
package pagination

import (
	"encoding/base64"
	"encoding/json"
	"github.com/aarondl/opt/omit"
)

const (
	DirectionForward  = "forward"
	DirectionBackward = "backward"
	MaxPageSize       = 300
)

type Cursor struct {
	SortBy string `json:"sortBy"`
	Val    string `json:"val"`
}

func EncodeCursor(c Cursor) (string, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func DecodeCursor(s string) (Cursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return Cursor{}, err
	}

	var c Cursor
	err = json.Unmarshal(b, &c)
	return c, err
}

type Request struct {
	Next      omit.Val[int]    `json:"next,omitzero"`
	Cursor    omit.Val[string] `json:"cursor,omitzero"` // Encoded Cursor; consumers validate its sort and value.
	Direction string           `json:"direction,omitzero"`
}

// PageSize is the page size asked for, or the most a page may hold when that's unset or out of range
func (r Request) PageSize() int {
	size := r.Next.GetOrZero()
	if size < 1 || size > MaxPageSize {
		return MaxPageSize
	}
	return size
}

// PageDirection is backward when asked for, forward otherwise
func (r Request) PageDirection() string {
	if r.Direction == DirectionBackward {
		return DirectionBackward
	}
	return DirectionForward
}

func (r Request) IsFirstPage() bool {
	cursor, _ := r.Cursor.Get()
	return cursor == ""
}

type Result[T any] struct {
	Items           []T
	NextCursor      string
	PreviousCursor  string
	HasNextPage     bool
	HasPreviousPage bool
}
