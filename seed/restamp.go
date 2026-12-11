package seed

import (
	"time"

	"github.com/factorialhq/factor/psql"

	"github.com/aarondl/opt/null"
	"github.com/aarondl/opt/omit"
	"github.com/aarondl/opt/omitnull"
)

// restampBatch is how many rows UpdateBatches updates per statement
const restampBatch = 1000

// Stamps moves a row's times written during the seed to simulated time, leaving older ones and ones a fix already
// backdated, and notes whether it moved any
type Stamps struct {
	c     *Clock
	moved bool
}

// At is t in simulated time, or omitted when t wasn't written during the seed
func (s *Stamps) At(t time.Time) omit.Val[time.Time] {
	if !s.c.DuringSeed(t) {
		return omit.Val[time.Time]{}
	}
	s.moved = true
	return omit.From(s.c.SimForDB(t))
}

// AtNull is At for a nullable time
func (s *Stamps) AtNull(t null.Val[time.Time]) omitnull.Val[time.Time] {
	if v, ok := t.Get(); ok && s.c.DuringSeed(v) {
		s.moved = true
		return omitnull.From(s.c.SimForDB(v))
	}
	return omitnull.Val[time.Time]{}
}

// RestampRows reads every row of table in session and updates those stamp moved a time of, in batches. stamp builds the row's
// update from Stamps.At and Stamps.AtNull for each time column.
func RestampRows[T, U, R any, A interface{ Select() psql.FromClause }](session psql.Session, c *Clock, table A, update func(psql.Session, []U) ([]R, error), stamp func(*Stamps, T) U) error {
	rows, err := psql.Scan[T](session, table.Select())
	if err != nil {
		return err
	}
	updates := []U{}
	for _, row := range rows {
		s := &Stamps{c: c}
		if u := stamp(s, row); s.moved {
			updates = append(updates, u)
		}
	}
	return UpdateBatches(session, updates, update)
}

// UpdateBatches runs update over updates restampBatch at a time
func UpdateBatches[U, R any](session psql.Session, updates []U, update func(psql.Session, []U) ([]R, error)) error {
	for start := 0; start < len(updates); start += restampBatch {
		if _, err := update(session, updates[start:min(start+restampBatch, len(updates))]); err != nil {
			return err
		}
	}
	return nil
}
