package pgtestdb

import (
	"strings"
	"testing"
)

func TestRunNameFitsPostgresNames(t *testing.T) {
	t.Parallel()
	prefix := RunPrefix("app", "itrun")
	name := RunName(prefix, "1_"+strings.Repeat("x", 100))
	if len(name) != MaxNameBytes {
		t.Fatalf("len %d, want %d", len(name), MaxNameBytes)
	}
	if !strings.HasPrefix(name, prefix+"_1_") {
		t.Fatalf("%q lost its prefix or counter", name)
	}
	if short := RunName(prefix, "template"); short != prefix+"_template" {
		t.Fatalf("short name changed: %q", short)
	}
}

func TestRunNameRefusesAPrefixWithNoRoomForACounter(t *testing.T) {
	t.Parallel()
	defer func() {
		if recover() == nil {
			t.Fatal("want a panic")
		}
	}()
	RunName(strings.Repeat("p", MaxNameBytes-7), "1")
}
