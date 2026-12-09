package fracindex

import (
	"bytes"
	"cmp"
	"log"
	"slices"
	"strings"

	. "github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
)

/*
Reorders repair the window they touch, so ordinary use keeps itself tidy. Two things still accumulate: a region that
stayed too tight after its one repair, and rows left sharing a key by concurrent reorders, which nothing revisits until
someone happens to move a row there. Maintain sweeps each ordered table for those rows and repairs the window around
them. It is the backstop every "log it and move on" path assumes, so run it periodically.
*/

const (
	// Anchors repaired per table per pass. Each repair locks its window, so a pass stays short; the table's cursor lets
	// the next pass continue after the last anchor instead of starting over.
	MaintenanceAnchorsPerTable = 50
	// Rows a pass reads per table looking for anchors, from the table's cursor. Bounds a healthy table's scan, which
	// finds nothing, to one index range; a larger table is swept over several passes.
	MaintenanceScanRows = 100_000
	// Rows rewritten around each anchor. Wider than a reorder's repair, because this runs on regions that a
	// reorder-sized window already failed to fix.
	MaintenanceRowsBefore = 32
	MaintenanceRowsAfter  = 32
	// Maintenance yields to user transactions: a repair that can't get its locks quickly fails and is retried next pass,
	// rather than holding a connection and blocking every later pass.
	MaintenanceLockTimeout = "2s"
	// Backstop for one statement; a scan reads at most MaintenanceScanRows rows.
	MaintenanceStatementTimeout = "60s"
)

// Cursor is where a table's next anchor scan starts: after this key and id in the table's order. The zero value sorts
// before every valid key, so it scans from the start.
type Cursor struct {
	OrderKey string
	Id       uuid.UUID
}

type MaintenanceResult struct {
	Table string
	// Anchors whose window was repaired
	Repaired int
	// Anchors still reporting needs_rebalance after their repair
	StillTight int
	// Anchors whose repair errored, e.g. the row was deleted after the scan
	Failed int
}

// InTx runs work in its own transaction: commit on nil, roll back on error.
type InTx func(work func(session Session) error) error

/*
Maintain repairs crowded regions in tables and returns what it did.

An anchor is a row whose key has reached the rebalance length, or a row sharing a key with the row before it in the
table's order. Each table's scan starts at its entry in cursors and reads at most MaintenanceScanRows rows from there, so
anchors that can't be repaired yet don't stop later ones from ever being reached, and a large table is swept over
several passes. cursors is updated in place: it holds the last anchor after a full batch of anchors, otherwise the last
row read; once a scan reaches the end of the table's order it goes back to the start. A nil map scans every table from
the start.

Each scan and repair gets its own transaction via inTx. A failed statement aborts its whole transaction, so sharing one
would lose the pass; separate ones also release each window's locks right away.
*/
func Maintain(inTx InTx, tables []Config, cursors map[string]Cursor) []MaintenanceResult {
	// table names are spliced into the scan
	if err := Validate(tables); err != nil {
		log.Printf("WARNING: fractional index maintenance skipped: %v", err)
		return nil
	}
	results := make([]MaintenanceResult, 0, len(tables))
	for _, table := range tables {
		res := MaintenanceResult{Table: table.Table}
		var scan anchorScan
		err := inTx(func(session Session) error {
			if err := maintenanceTimeouts(session); err != nil {
				return err
			}
			var err error
			scan, err = maintenanceAnchors(session, table.Table, cursors[table.Table], MaintenanceScanRows)
			return err
		})
		if err != nil {
			log.Printf("WARNING: fractional index maintenance could not scan %s: %v", table.Table, err)
			results = append(results, res)
			continue
		}
		if cursors != nil {
			if next, more := scan.next(); more {
				cursors[table.Table] = next
			} else {
				delete(cursors, table.Table)
			}
		}
		anchors := scan.anchors

		for _, a := range anchors {
			var repaired result
			err := inTx(func(session Session) error {
				if err := maintenanceTimeouts(session); err != nil {
					return err
				}
				var err error
				repaired, err = repair(session, table, a.Id, MaintenanceRowsBefore, MaintenanceRowsAfter)
				return err
			})
			if err != nil {
				log.Printf("WARNING: fractional index maintenance could not repair %s around %s: %v", table.Table, a.Id, err)
				res.Failed++
				continue
			}
			if repaired.UpdatedCount > 0 {
				res.Repaired++
			}
			if repaired.NeedsRebalance {
				res.StillTight++
			}
		}
		if res.Repaired > 0 || res.StillTight > 0 || res.Failed > 0 {
			log.Printf("fractional index maintenance: table=%s repaired=%d still_tight=%d failed=%d", table.Table, res.Repaired, res.StillTight, res.Failed)
		}
		results = append(results, res)
	}
	return results
}

// maintenanceTimeouts bounds one maintenance transaction; see the timeout constants.
func maintenanceTimeouts(session Session) error {
	if _, err := Exec(session, Raw("set local lock_timeout = '"+MaintenanceLockTimeout+"'")); err != nil {
		return err
	}
	_, err := Exec(session, Raw("set local statement_timeout = '"+MaintenanceStatementTimeout+"'"))
	return err
}

type anchor struct {
	Id       uuid.UUID
	OrderKey string
}

// anchorScan is what one pass read from a table: its anchors in order, whether it read its limit, and the last row it read
type anchorScan struct {
	anchors []anchor
	full    bool // read as many rows as it could, so the table may go on past last
	last    Cursor
}

// next is where the table's next pass starts, or more is false when this pass reached the end of the table
func (s anchorScan) next() (next Cursor, more bool) {
	if len(s.anchors) == MaintenanceAnchorsPerTable {
		// the pass repairs only these, so the next one starts after the last, even if this read further
		last := s.anchors[len(s.anchors)-1]
		return Cursor{OrderKey: last.OrderKey, Id: last.Id}, true
	}
	return s.last, s.full
}

type anchorScanRow struct {
	Scanned        int        `db:"scanned"`
	LastId         *uuid.UUID `db:"last_id"`
	LastOrderKey   *string    `db:"last_order_key"`
	AnchorId       *uuid.UUID `db:"anchor_id"`
	AnchorOrderKey *string    `db:"anchor_order_key"`
}

/*
maintenanceAnchors reads at most scanRows rows after cursor, in the table's order, and returns up to
MaintenanceAnchorsPerTable of them worth repairing: keys at the rebalance length, and keys equal to the row before them,
the first row's being cursor's. A pass's work is bounded by the rows it reads, not by how many anchors it finds, so a
healthy table costs one index range per pass and a large one is swept over several passes instead of timing out every
time.

The table name is spliced in raw: it comes from the caller's list of ordered tables, never from a request.
*/
func maintenanceAnchors(session Session, table string, cursor Cursor, scanRows int) (anchorScan, error) {
	read := Select(Raw("t.id"), Raw("t.order_key")).From(Raw(table)).As("t").
		Where(
			// keeps a nullable order_key's unordered rows, which sort last, out of the index range
			Raw("t.order_key is not null"),
			Tuple(Raw("t.order_key"), Raw("t.id")).GT(Tuple(Arg(cursor.OrderKey), Arg(cursor.Id))),
		).
		OrderBy(Order{Expr: Raw("t.order_key")}, Order{Expr: Raw("t.id")}).
		Limit(Arg(scanRows))
	// marked over the limited read, which comes out of the index already in this order, so the window needs no sort
	chunk := Select(Raw("r.id"), Raw("r.order_key"), GroupSep{Exprs: []Expr{
		Raw("length(r.order_key) >= "), Arg(RebalanceLength),
		Raw(" or r.order_key = lag(r.order_key, 1, "), Cast(Arg(cursor.OrderKey), "text"), Raw(") over (order by r.order_key, r.id)"),
	}}).From(Wrap(read)).As("r")
	summary := Wrap(Select(
		Raw("(select count(*) from chunk)::integer as scanned"),
		Raw("l.id as last_id"),
		Raw("l.order_key as last_order_key"),
	).From(Raw("(select 1) one")).LeftJoin(Wrap(Select(Raw("c.id"), Raw("c.order_key")).From(Raw("chunk")).As("c").
		OrderBy(Order{Expr: Raw("c.order_key"), Desc: true}, Order{Expr: Raw("c.id"), Desc: true}).Limit(Raw("1")))).As("l").On(Raw("true")))
	anchors := Wrap(Select(Raw("c.id"), Raw("c.order_key")).From(Raw("chunk")).As("c").Where(Raw("c.is_anchor")).
		OrderBy(Order{Expr: Raw("c.order_key")}, Order{Expr: Raw("c.id")}).
		Limit(Arg(MaintenanceAnchorsPerTable)))
	rows, err := Scan[anchorScanRow](session, With(CTE("chunk", "id", "order_key", "is_anchor").As(chunk)).
		Select(Raw("s.scanned"), Raw("s.last_id"), Raw("s.last_order_key"), Raw("a.id as anchor_id"), Raw("a.order_key as anchor_order_key")).
		From(summary).As("s").
		LeftJoin(anchors).As("a").On(Raw("true")))
	if err != nil || len(rows) == 0 {
		return anchorScan{}, err
	}
	scan := anchorScan{full: rows[0].Scanned == scanRows}
	if rows[0].LastId != nil {
		scan.last = Cursor{OrderKey: *rows[0].LastOrderKey, Id: *rows[0].LastId}
	}
	for _, row := range rows {
		if row.AnchorId != nil {
			scan.anchors = append(scan.anchors, anchor{Id: *row.AnchorId, OrderKey: *row.AnchorOrderKey})
		}
	}
	// key, then id: the table's order, which a join doesn't promise to keep
	slices.SortFunc(scan.anchors, func(a, b anchor) int {
		return cmp.Or(strings.Compare(a.OrderKey, b.OrderKey), bytes.Compare(a.Id[:], b.Id[:]))
	})
	return scan, nil
}
