package main

import (
	"bytes"
	"os"
	"testing"
)

func TestSignalsAreUpToDate(t *testing.T) {
	t.Parallel()
	want, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../uisignals/signals.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("uisignals/signals.go is stale: run go generate in uisignals")
	}
}
