// Package model holds structs nested in signalgen's test defs, from outside the defs' package
package model

import (
	"github.com/aarondl/opt/omit"
	"github.com/google/uuid"
)

type Kind string

type Page struct {
	Next   omit.Val[int]         `json:"next"`
	Kinds  []Kind                `json:"kinds"`
	Owners omit.Val[[]uuid.UUID] `json:"owners"`
}

// Tagged has a persist tag, which only a def's own fields may have
type Tagged struct {
	Name string `json:"name" persist:"true"`
}
