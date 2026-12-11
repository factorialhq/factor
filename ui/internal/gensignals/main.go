// Command gensignals writes uisignals/signals.go from uidefs; run it with go generate in uisignals
package main

import (
	"os"

	"github.com/factorialhq/factor/signalgen"
	"github.com/factorialhq/factor/ui/internal/uidefs"
)

func main() {
	src, err := generate()
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile("signals.go", src, 0o644); err != nil {
		panic(err)
	}
}

func generate() ([]byte, error) {
	return signalgen.Generate(signalgen.Config{Package: "uisignals", Regenerate: "go generate"},
		signalgen.Def[uidefs.ClickToEdit](),
		signalgen.Def[uidefs.IconDropdownMenu](),
		signalgen.Def[uidefs.CollectionSignals](),
	)
}
