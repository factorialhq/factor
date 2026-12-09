package psql

import (
	"strings"
	"testing"
)

// a queue's claim: lock only the claimed table's row, and take the next free one past rows another claim holds
func TestForUpdateOfSkipLocked(t *testing.T) {
	q := Select(Raw("q.id")).From(Raw("queue q join users u on u.id = q.user_id")).Limit(Arg(1)).ForUpdateOf("q").SkipLocked()
	got := strings.Join(strings.Fields(Build(q).Sql), " ")
	if !strings.HasSuffix(got, "for update of q skip locked") {
		t.Fatalf("got %q", got)
	}
}
