package pagination

import (
	"testing"

	"github.com/aarondl/opt/omit"
)

func TestRequest(t *testing.T) {
	t.Parallel()
	sizes := []struct {
		name     string
		request  Request
		expected int
	}{
		{name: "defaults to max", expected: MaxPageSize},
		{name: "uses requested size", request: Request{Next: omit.From(50)}, expected: 50},
		{name: "caps requested size at max", request: Request{Next: omit.From(MaxPageSize + 1)}, expected: MaxPageSize},
		{name: "a size under one is max", request: Request{Next: omit.From(0)}, expected: MaxPageSize},
	}
	for _, test := range sizes {
		if actual := test.request.PageSize(); actual != test.expected {
			t.Errorf("%s: expected page size %d, got %d", test.name, test.expected, actual)
		}
	}
	if (Request{}).PageDirection() != DirectionForward || (Request{Direction: "sideways"}).PageDirection() != DirectionForward ||
		(Request{Direction: DirectionBackward}).PageDirection() != DirectionBackward {
		t.Error("expected backward only when asked for, forward otherwise")
	}
	if !(Request{}).IsFirstPage() || !(Request{Cursor: omit.From("")}).IsFirstPage() || (Request{Cursor: omit.From("c")}).IsFirstPage() {
		t.Error("expected the first page to be the one without a cursor")
	}
}
