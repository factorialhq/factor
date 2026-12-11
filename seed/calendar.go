package seed

import "time"

// Calendar places a seed's moments around its anchor, the seed's "now": days relative to the anchor's day and wall
// clock hours of the day in its location, working days (Monday to Friday), and working hours (its Shift). A story
// placed in working days keeps its order and its gaps whatever weekday the seed runs on. Make one with NewCalendar.
type Calendar struct {
	loc *time.Location
	// the seed's now, to the minute
	anchor time.Time
	shift  Shift
}

// Shift is the working day, in hours of the day (6.5 is 6:30)
type Shift struct {
	// work starting from Start and before End is left where it is
	Start, End float64
	// work outside it moves to Open, on the same day before Start or the next working day after End
	Open float64
	// WorkTimeBefore steps work that can't end in it back to Close the day before
	Close float64
	// WorkTimeBefore leaves work longer than this where it is
	Longest time.Duration
}

// NewCalendar places a calendar around anchor in loc, working shift. It panics unless Open and Close are in the shift
// and Longest fits between Start and Close, so WorkTimeBefore always finds a day.
func NewCalendar(anchor time.Time, loc *time.Location, shift Shift) *Calendar {
	if !(shift.Start <= shift.Open && shift.Open < shift.End && shift.Start < shift.Close && shift.Close <= shift.End &&
		shift.Longest <= hours(shift.Close-shift.Start)) {
		panic("seed: Shift needs Start <= Open < End, Start < Close <= End and Longest <= Close - Start")
	}
	return &Calendar{loc: loc, anchor: anchor.In(loc).Truncate(time.Minute), shift: shift}
}

// Anchor is the seed's now, to the minute, in Loc
func (c *Calendar) Anchor() time.Time { return c.anchor }

// Loc is the calendar's location
func (c *Calendar) Loc() *time.Location { return c.loc }

// At is the wall clock hour in Loc on a day relative to the anchor's day: 7 is 7:00 on a day the clocks change too
func (c *Calendar) At(day int, hour float64) time.Time { return c.dayAt(c.anchor, day, hour) }

// Ago is hours before the anchor
func (c *Calendar) Ago(h float64) time.Time { return c.anchor.Add(-hours(h)) }

// Workday is whether the day relative to the anchor's is a working day
func (c *Calendar) Workday(day int) bool { return c.isWorkday(c.At(day, 12)) }

// WorkdayBack is the day, relative to the anchor's, that is n working days before it
func (c *Calendar) WorkdayBack(n int) int {
	day := 0
	for n > 0 {
		day--
		if c.Workday(day) {
			n--
		}
	}
	return day
}

// WorkdaysAgo is the hour on the day n working days before the anchor's
func (c *Calendar) WorkdaysAgo(n int, hour float64) time.Time { return c.At(c.WorkdayBack(n), hour) }

// WorkTime moves t into working hours, see Shift
func (c *Calendar) WorkTime(t time.Time) time.Time {
	t = t.In(c.loc)
	hour := hourOf(t)
	if hour >= c.shift.End {
		t = c.dayAt(t, 1, c.shift.Open)
	} else if hour < c.shift.Start {
		t = c.dayAt(t, 0, c.shift.Open)
	}
	for !c.isWorkday(t) {
		t = c.dayAt(t, 1, c.shift.Open)
	}
	return t
}

// WorkTimeBefore is the latest end at or before t for work of the given length that starts no earlier than Start on the
// day it ends, stepping back a day at a time, for two weeks at most
func (c *Calendar) WorkTimeBefore(t time.Time, length time.Duration) time.Time {
	if length > c.shift.Longest {
		return t
	}
	for range 14 {
		start := t.Add(-length).In(c.loc)
		if hourOf(start) >= c.shift.Start && c.isWorkday(start) && start.Day() == t.In(c.loc).Day() {
			return t
		}
		t = c.dayAt(t.In(c.loc), -1, c.shift.Close)
	}
	return t
}

func (c *Calendar) isWorkday(t time.Time) bool {
	weekday := t.In(c.loc).Weekday()
	return weekday != time.Saturday && weekday != time.Sunday
}

// dayAt is the wall clock hour on the day days after t's, in Loc: 7 is 7:00 on a day the clocks change too. A wall
// time the clocks skip is the moment they change, so a later hour is never an earlier time.
func (c *Calendar) dayAt(t time.Time, days int, hour float64) time.Time {
	y, m, d := t.In(c.loc).Date()
	// split into fields: the hour in nanoseconds overflows a 32-bit int
	since := hours(hour)
	h, min, sec, ns := int(since/time.Hour), int(since%time.Hour/time.Minute), int(since%time.Minute/time.Second), int(since%time.Second)
	at := time.Date(y, m, d+days, h, min, sec, ns, c.loc)
	// the wall time asked for and the one time.Date gave, compared as if there were no clock changes
	want := time.Date(y, m, d+days, h, min, sec, ns, time.UTC)
	got := time.Date(at.Year(), at.Month(), at.Day(), at.Hour(), at.Minute(), at.Second(), at.Nanosecond(), time.UTC)
	if got.Equal(want) {
		return at
	}
	start, end := at.ZoneBounds()
	if got.Before(want) {
		return end
	}
	return start
}

func hours(h float64) time.Duration { return time.Duration(h * float64(time.Hour)) }

func hourOf(t time.Time) float64 { return float64(t.Hour()) + float64(t.Minute())/60 }
