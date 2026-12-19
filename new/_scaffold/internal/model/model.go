/*
Package model is the API's request and response types, and where it's mounted: what internal/app's data functions take
and return (app names them by alias, as its pages use them too), what internal/api describes its routes with, and what
the generated client and scaffoldctl send and decode. It imports nothing of the server, so the route generator builds
whatever state the generated code is in, and scaffoldctl doesn't link the server.
*/
package model

import (
	"time"

	"github.com/google/uuid"
)

// API_PREFIX starts every API route's path
const API_PREFIX = "/api/v1/"

// Note is one of an org's notes
type Note struct {
	Id        uuid.UUID `json:"id"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

// NoteCreate is a note to add
type NoteCreate struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// NoteUpdate replaces note Id's title and body
type NoteUpdate struct {
	Id    uuid.UUID `json:"id"`
	Title string    `json:"title"`
	Body  string    `json:"body"`
}

// NoteDelete names a note to delete
type NoteDelete struct {
	Id uuid.UUID `json:"id"`
}

/*
NotesQuery is which notes a query answers, newest first (by CreatedAt, then Id): Limit of them, the app's default when
0. The next page is the notes before the last one answered: its CreatedAt and Id as BeforeCreatedAt and BeforeId, both
set or neither.
*/
type NotesQuery struct {
	Limit           int       `json:"limit,omitzero"`
	BeforeCreatedAt time.Time `json:"before_created_at,omitzero"`
	BeforeId        uuid.UUID `json:"before_id,omitzero"`
}

// RowsChanged is how many rows a write changed: pkg/web's RowsChanged, which the write routes answer, declared here so
// the client needn't import pkg/web
type RowsChanged struct {
	RowsChanged int64 `json:"rows_changed"`
}
