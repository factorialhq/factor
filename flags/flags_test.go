package flags

import (
	"errors"
	"strings"
	"testing"
)

func panics(t *testing.T, want string, fn func()) {
	t.Helper()
	defer func() {
		r := recover()
		if r == nil || !strings.Contains(r.(string), want) {
			t.Fatalf("want a panic mentioning %q, got %v", want, r)
		}
	}()
	fn()
}

func TestNewChecksNames(t *testing.T) {
	t.Parallel()
	panics(t, "lower snake case", func() { New(Flag{Name: "Queues"}) })
	panics(t, "lower snake case", func() { New(Flag{Name: "new-ui"}) })
	panics(t, "defined twice", func() { New(Flag{Name: "a"}, Flag{Name: "a"}) })
	New(Flag{Name: "a"}, Flag{Name: "b_2"})
	r := New()
	r.Define(Flag{Name: "a"})
	panics(t, "defined twice", func() { r.Define(Flag{Name: "a"}) })
}

func TestOnIsTheDefaultUntilOverridden(t *testing.T) {
	t.Parallel()
	off, on := Flag{Name: "off_by_default"}, Flag{Name: "on_by_default", Default: true}
	r := New(off, on)
	if r.On(off) || !r.On(on) {
		t.Fatal("before any load every flag is its default")
	}
	panics(t, "not defined", func() { r.On(Flag{Name: "missing"}) })

	restore := r.SetForTest(off, true)
	if !r.On(off) || !r.On(on) {
		t.Fatal("an override changes only its flag")
	}
	restore()
	if r.On(off) {
		t.Fatal("restore puts the snapshot back")
	}
}

func TestSetRefusesUnknownNames(t *testing.T) {
	t.Parallel()
	// refused before any query, so no session is needed
	err := New(Flag{Name: "a"}).Set(nil, "b", true, "")
	if !errors.Is(err, ErrUndefined) || !strings.Contains(err.Error(), `"b"`) {
		t.Fatalf("want an unknown flag error, got %v", err)
	}
}

func TestStateOverridden(t *testing.T) {
	t.Parallel()
	if (State{}).Overridden() {
		t.Fatal("no row, not overridden")
	}
}
