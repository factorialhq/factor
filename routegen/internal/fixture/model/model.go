// Package model is request and response types for routegen's tests
package model

import (
	"fmt"

	"github.com/aarondl/opt/null"
	"github.com/aarondl/opt/omit"
	"github.com/aarondl/opt/omitnull"
	"github.com/google/uuid"
)

type TaskAssignInput struct {
	Id       uuid.UUID        `json:"id"`
	Assignee omit.Val[string] `json:"assignee,omitzero"`
}

// TaskMoveInput's fields are keyed as encoding/json keys them
type TaskMoveInput struct {
	Id       uuid.UUID `json:"id"`
	Position int       `json:",omitempty"`
	Cache    string    `json:"-"`
}

type Base struct {
	Note string `json:"note"`
}

// TaskCreate embeds Base, whose fields join its own, and has no Input suffix
type TaskCreate struct {
	Base
	Title  string `json:"title"`
	Status Status `json:"status"`
}

type Query struct {
	Search string `json:"search"`
}

type NoTag struct {
	Title string
}

// Status is an int enum written as its name, as github.com/dmarkham/enumer makes them
type Status int

const (
	StatusOpen Status = iota
	StatusDone
)

func (s Status) String() string {
	switch s {
	case StatusOpen:
		return "OPEN"
	case StatusDone:
		return "DONE"
	}
	return fmt.Sprintf("Status(%d)", s)
}

func (s Status) IsAStatus() bool {
	return s == StatusOpen || s == StatusDone
}

type Child struct {
	Name string `json:"name"`
}

// Nulls has a field of each kind that can be null or left out
type Nulls struct {
	Plain    uuid.UUID           `json:"plain"`
	Pointer  *uuid.UUID          `json:"pointer"`
	Child    *Child              `json:"child"`
	Null     null.Val[uuid.UUID] `json:"null"`
	Omit     omit.Val[string]    `json:"omit,omitzero"`
	OmitNull omitnull.Val[int]   `json:"omit_null,omitzero"`
	Children omit.Val[[]Child]   `json:"children,omitzero"`
}
