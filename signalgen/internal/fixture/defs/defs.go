// Package defs holds signalgen's test defs
package defs

import (
	"time"

	"github.com/factorialhq/factor/signalgen/internal/fixture/model"
)

type Editor struct {
	Path   string           `json:"path" persist:"true"`
	Title  string           `json:"title" persist:"true"`
	Draft  string           `json:"draft" persist:"false"`
	Labels map[string][]int `json:"labels" persist:"false"`
	Page   model.Page       `json:"page" persist:"true"`
}

type Toggle struct {
	On bool `json:"on" persist:"true"`
}

type Untagged struct {
	On bool `json:"on"`
}

type NoJSON struct {
	On bool `persist:"true"`
}

type NestsTagged struct {
	Inner model.Tagged `json:"inner" persist:"true"`
}

// TwoNames nests one struct under two field names, which would generate it twice
type TwoNames struct {
	Page    model.Page `json:"page" persist:"true"`
	Scratch model.Page `json:"scratch" persist:"false"`
}

// Stamped has a struct that marshals itself, so it's one signal, not a nested struct
type Stamped struct {
	At time.Time `json:"at" persist:"true"`
}

// HoldsToggle nests another def, whose persist tags only a def's own fields may have
type HoldsToggle struct {
	Toggle Toggle `json:"toggle" persist:"true"`
}

// NamedSignal has a field named like the generated type's embedded ds.Signal
type NamedSignal struct {
	Signal bool `json:"signal" persist:"true"`
}
