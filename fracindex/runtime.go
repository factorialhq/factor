package fracindex

import (
	"errors"
	"fmt"
	"log"
	"slices"

	. "github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

/*
The functions place rows next to an anchor row and report needs_rebalance when the key space there is too narrow.
Order is global across each table; a table's scope column only marks where one scope's rows end. Callers own every
domain rule, including which rows may sit next to the anchor.
*/

// Rows repaired on each side of an anchor when a reorder reports needs_rebalance. The window is small on purpose: it
// locks the rows it rewrites, and Maintain handles regions that stay tight.
const (
	RepairRowsBefore = 8
	RepairRowsAfter  = 8
)

var (
	// ErrConflict wraps what a concurrent writer can cause: rows changed under an order write, or it deadlocked with
	// another. The transaction is aborted, so the caller retries
	ErrConflict = errors.New("fracindex: rows changed while writing their order")
	// ErrNoRoom is a move that found no room for its rows even after repairing the window around its anchor
	ErrNoRoom = errors.New("fracindex: no room to place the rows")
)

/*
WrapConflict wraps the errors a concurrent writer can cause in ErrConflict, for a caller running the generated functions
itself:

  - P0002 no_data_found: a moving row or anchor was deleted after the caller validated it and before the generated
    function locked it.
  - 40P01 deadlock_detected, 40001 serialization_failure: a reorder and its repair lock in two batches, so two reorders
    in one tight region can deadlock.
  - 55P03 lock_not_available: a row lock waited past lock_timeout.

Invalid arguments (22023) stay as they are: callers validate first, so reaching one is a bug.
*/
func WrapConflict(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	switch pgErr.Code {
	case "P0002", "40P01", "40001", "55P03":
		return fmt.Errorf("%w: %w", ErrConflict, err)
	}
	return err
}

// Table calls the generated functions of one ordered table, the one config was rendered from. S is the Go type of its
// scope column. A lock its triggers need taken first is config.AdvisoryLock, taken inside the generated functions
type Table[S any] struct{ config Config }

// NewTable panics on a config Validate refuses, since its names are spliced into SQL, and on a uuid.UUID or bool S
// that isn't config's ScopeType: either would otherwise fail only on the first reorder
func NewTable[S any](config Config) Table[S] {
	if err := Validate([]Config{config}); err != nil {
		panic(err)
	}
	want := ""
	switch any(*new(S)).(type) {
	case uuid.UUID:
		want = "uuid"
	case bool:
		want = "bool"
	}
	if want != "" && want != config.scopeType() {
		panic(fmt.Sprintf("fracindex: table %q has ScopeType %q, but its Go handle scopes by %s", config.Table, config.scopeType(), want))
	}
	return Table[S]{config}
}

// ScopeEndKeysFunction is the generated function KeysForScopes calls, for a caller writing its rows in the same
// statement
func (t Table[S]) ScopeEndKeysFunction() string { return t.config.ScopeEndKeysFunction() }

type result struct {
	UpdatedCount   int64 `db:"updated_count"`
	NeedsRebalance bool  `db:"needs_rebalance"`
}

func call(session Session, function string, args ...Expr) (result, error) {
	r, err := One[result](session, Select(Raw("r.updated_count"), Raw("r.needs_rebalance")).From(Func(function, args...)).As("r"))
	return r, WrapConflict(err)
}

func repair(session Session, config Config, anchorID uuid.UUID, before, after int) (result, error) {
	return call(session, config.RepairWindowFunction(), Arg(anchorID), Arg(before), Arg(after))
}

// MoveBefore places ids directly before anchorID, keeping the moving rows' current relative order
func (t Table[S]) MoveBefore(session Session, ids []uuid.UUID, anchorID uuid.UUID) (int64, error) {
	return t.move(session, t.config.InsertBeforeFunction(), ids, anchorID)
}

// MoveAfter places ids directly after anchorID, keeping the moving rows' current relative order
func (t Table[S]) MoveAfter(session Session, ids []uuid.UUID, anchorID uuid.UUID) (int64, error) {
	return t.move(session, t.config.InsertAfterFunction(), ids, anchorID)
}

/*
move runs one of the generated insert functions and reacts to needs_rebalance:

  - rows moved: their keys are valid but long, so repair the window around the anchor.
  - nothing moved: there was no room at all, so repair that window and try once more.

No retry loop: if the retry still moves nothing, return ErrNoRoom and leave the region to Maintain.
*/
func (t Table[S]) move(session Session, function string, ids []uuid.UUID, anchorID uuid.UUID) (int64, error) {
	r, err := call(session, function, Arg(ids), Arg(anchorID))
	if err != nil || !r.NeedsRebalance {
		return r.UpdatedCount, err
	}
	if _, err := repair(session, t.config, anchorID, RepairRowsBefore, RepairRowsAfter); err != nil {
		return 0, err
	}
	if r.UpdatedCount > 0 {
		return r.UpdatedCount, nil
	}
	r, err = call(session, function, Arg(ids), Arg(anchorID))
	if err != nil {
		return 0, err
	}
	if r.NeedsRebalance {
		log.Printf("%s still needs a rebalance around %s after repairing its window", function, anchorID)
	}
	if r.UpdatedCount == 0 {
		return 0, ErrNoRoom
	}
	return r.UpdatedCount, nil
}

type ScopeKeys struct {
	// Keys[i] belongs at the end of scopes[i]
	Keys           []string `db:"keys"`
	NeedsRebalance bool     `db:"needs_rebalance"`
	// RepairAnchorIds go to RepairWindows once the caller's rows are written
	RepairAnchorIds []uuid.UUID `db:"repair_anchor_ids"`
}

/*
KeysForScopes returns one key per scope value, for the end of that scope. The rows are written by the caller, so
creating a row costs a single insert.

When a scope's key space is tight the generated function reports that scope's last row. Callers write their rows first
and then call RepairWindows. If the keys still fit at the scope's edge, the new rows are inside the repaired window. If
the edge had no room at all, the keys came from the end of the table: the rows are still last in their scope but stay
at the table's end for good, because a repair never changes order. The repair then only compacts the tight edge so
later appends fit there.
*/
func (t Table[S]) KeysForScopes(session Session, scopes []S) (ScopeKeys, error) {
	if len(scopes) == 0 {
		return ScopeKeys{Keys: []string{}}, nil
	}
	keys, err := One[ScopeKeys](session, Select(Raw("r.keys"), Raw("r.needs_rebalance"), Raw("r.repair_anchor_ids")).
		From(Func(t.ScopeEndKeysFunction(), Arg(scopes))).As("r"))
	return keys, WrapConflict(err)
}

type repairedWindow struct {
	AnchorId       uuid.UUID `db:"anchor_id"`
	NeedsRebalance bool      `db:"needs_rebalance"`
}

/*
RepairWindows repairs the regions reported by KeysForScopes, after the caller has written its rows, in one statement:
the repair function runs once per anchor, in the anchors' order, each call seeing the rows the one before it rewrote.
*/
func (t Table[S]) RepairWindows(session Session, anchorIDs []uuid.UUID) error {
	if len(anchorIDs) == 0 {
		return nil
	}
	repaired, err := Scan[repairedWindow](session, Select(Raw("a.anchor_id"), Raw("r.needs_rebalance")).
		From(Wrap(Select(Raw("*")).From(Func("unnest", Cast(Arg(anchorIDs), "uuid[]"))))).AsTable("a", "anchor_id").
		CrossJoin(Func(t.config.RepairWindowFunction(), Raw("a.anchor_id"), Arg(RepairRowsBefore), Arg(RepairRowsAfter))).As("r"))
	if err != nil {
		return WrapConflict(err)
	}
	for _, r := range repaired {
		if r.NeedsRebalance {
			log.Printf("%s still needs a rebalance around %s after repairing its window", t.config.RepairWindowFunction(), r.AnchorId)
		}
	}
	return nil
}

type tieKeys struct {
	Start int      `db:"start"`
	Keys  []string `db:"keys"`
}

/*
PermutedKeys sorts a scope's own keys so they can be reassigned in a new order, keeping the scope's place in the table.

A tie (left by concurrent reorders) would let the id tiebreak undo the new order, so each run of equal keys keeps its
first key and gets fresh keys up to the next distinct key. A run with no room stays tied for Maintain. Every run's keys
come from one statement, and none when there are no ties.
*/
func PermutedKeys(session Session, keys []string) ([]string, error) {
	sorted := slices.Clone(keys)
	slices.Sort(sorted)
	var starts, counts []int
	var lowers, uppers []string
	ends := map[int]int{}
	for start := 0; start < len(sorted); {
		end := start + 1
		for end < len(sorted) && sorted[end] == sorted[start] {
			end++
		}
		if end-start > 1 {
			upperKey := ""
			if end < len(sorted) {
				upperKey = sorted[end]
			}
			starts, lowers, uppers, counts = append(starts, start), append(lowers, sorted[start]), append(uppers, upperKey), append(counts, end-start-1)
			ends[start] = end
		}
		start = end
	}
	if len(starts) == 0 {
		return sorted, nil
	}
	runs := Wrap(Select(Raw("*")).From(Func("unnest",
		Cast(Arg(starts), "integer[]"), Cast(Arg(lowers), "text[]"), Cast(Arg(uppers), "text[]"), Cast(Arg(counts), "integer[]"))))
	generated, err := Scan[tieKeys](session, Select(Raw("t.start"), Raw("k.keys")).
		From(runs).AsTable("t", "start", "lower_key", "upper_key", "num").
		CrossJoin(Func(sharedName, Raw("t.lower_key"), Raw("t.upper_key"), Raw("t.num"))).As("k"))
	if err != nil {
		return nil, err
	}
	for _, run := range generated {
		if run.Keys == nil {
			log.Printf("no room to separate %d rows sharing order key %q", ends[run.Start]-run.Start, sorted[run.Start])
		} else {
			copy(sorted[run.Start+1:ends[run.Start]], run.Keys)
		}
	}
	return sorted, nil
}
