package seed

import (
	"container/heap"
	"testing"
	"time"
	// the DST checks need America/Los_Angeles wherever they run
	_ "time/tzdata"
)

func la(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestTimelineOrdersByTimeThenQueueOrder(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 1, 5, 8, 0, 0, 0, time.UTC)
	var tl Timeline
	got := []string{}
	tl.At(t0.Add(time.Hour), func() { got = append(got, "b") })
	tl.At(t0, func() {
		got = append(got, "a")
		// queued while running, at the same time as b: runs after it
		tl.At(t0.Add(time.Hour), func() { got = append(got, "c") })
	})
	tl.At(t0.Add(time.Hour), func() { got = append(got, "b2") })
	// what Run does, without a clock
	for tl.Len() > 0 {
		heap.Pop(&tl.queue).(event).fn()
	}
	want := []string{"a", "b", "b2", "c"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestCalendarWorkdays(t *testing.T) {
	t.Parallel()
	loc := la(t)
	// a Monday
	cal := NewCalendar(time.Date(2026, 3, 9, 15, 30, 45, 0, loc), loc, testShift)
	if !cal.Anchor().Equal(time.Date(2026, 3, 9, 15, 30, 0, 0, loc)) {
		t.Fatalf("anchor not truncated to the minute: %v", cal.Anchor())
	}
	if got := cal.WorkdayBack(1); got != -3 {
		t.Fatalf("one working day before a Monday is the Friday, day -3; got %d", got)
	}
	if got := cal.WorkdayBack(6); got != -10 {
		t.Fatalf("six working days before a Monday is the Friday before last, day -10; got %d", got)
	}
	if cal.Workday(-1) || cal.Workday(-2) || !cal.Workday(0) {
		t.Fatal("weekend days count as working days")
	}
	if got, want := cal.At(-1, 9.5), time.Date(2026, 3, 8, 9, 30, 0, 0, loc); !got.Equal(want) {
		// 8 March 2026 is the spring forward day: At is wall clock time
		t.Fatalf("At(-1, 9.5) = %v, want %v", got, want)
	}
	// 2:00 to 3:00 doesn't happen that day: it is 3:00, and later hours are never earlier times
	spring := time.Date(2026, 3, 8, 3, 0, 0, 0, loc)
	if got := cal.At(-1, 2.5); !got.Equal(spring) {
		t.Fatalf("At(-1, 2.5) = %v, want %v", got, spring)
	}
	for h := 0.0; h < 6; h += 0.05 {
		if cal.At(-1, h+0.05).Before(cal.At(-1, h)) {
			t.Fatalf("At(-1, %v) is before At(-1, %v)", h+0.05, h)
		}
	}
}

func TestCalendarSkippedHoursElsewhere(t *testing.T) {
	t.Parallel()
	// east of UTC: 2:30 on 29 March 2026 in Berlin doesn't happen, it is 3:00
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	cal := NewCalendar(time.Date(2026, 3, 30, 12, 0, 0, 0, berlin), berlin, testShift)
	if got, want := cal.At(-1, 2.5), time.Date(2026, 3, 29, 3, 0, 0, 0, berlin); !got.Equal(want) {
		t.Fatalf("Berlin At(-1, 2.5) = %v, want %v", got, want)
	}
	// clocks change at midnight: 0:30 on 6 September 2026 in Santiago doesn't happen, the day after the 5th is still the 6th
	santiago, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	cal = NewCalendar(time.Date(2026, 9, 5, 0, 30, 0, 0, santiago), santiago, testShift)
	if got := cal.At(1, 12); got.Day() != 6 || got.Hour() != 12 {
		t.Fatalf("Santiago At(1, 12) = %v, want 6 September 12:00", got)
	}
}

func TestCalendarWorkTime(t *testing.T) {
	t.Parallel()
	loc := la(t)
	cal := NewCalendar(time.Date(2026, 3, 9, 12, 0, 0, 0, loc), loc, testShift)
	cases := []struct{ in, want time.Time }{
		// in hours: left alone
		{time.Date(2026, 3, 9, 10, 0, 0, 0, loc), time.Date(2026, 3, 9, 10, 0, 0, 0, loc)},
		// before the shift: 7:00 the same day
		{time.Date(2026, 3, 9, 5, 0, 0, 0, loc), time.Date(2026, 3, 9, 7, 0, 0, 0, loc)},
		// after it: 7:00 the next day
		{time.Date(2026, 3, 9, 22, 0, 0, 0, loc), time.Date(2026, 3, 10, 7, 0, 0, 0, loc)},
		// Friday night: Monday, 7:00 on the wall clock across spring forward
		{time.Date(2026, 3, 6, 21, 30, 0, 0, loc), time.Date(2026, 3, 9, 7, 0, 0, 0, loc)},
	}
	for _, c := range cases {
		if got := cal.WorkTime(c.in); !got.Equal(c.want) {
			t.Errorf("WorkTime(%v) = %v, want %v", c.in, got, c.want)
		}
	}
	// two hours of work can't end at 7:00 Monday: it ends 20:30 the Friday before
	if got, want := cal.WorkTimeBefore(time.Date(2026, 3, 9, 7, 0, 0, 0, loc), 2*time.Hour), time.Date(2026, 3, 6, 20, 30, 0, 0, loc); !got.Equal(want) {
		t.Errorf("WorkTimeBefore = %v, want %v", got, want)
	}
	if got, want := cal.WorkTimeBefore(time.Date(2026, 3, 9, 11, 0, 0, 0, loc), 2*time.Hour), time.Date(2026, 3, 9, 11, 0, 0, 0, loc); !got.Equal(want) {
		t.Errorf("WorkTimeBefore = %v, want %v", got, want)
	}
}

func TestV7RoundTrip(t *testing.T) {
	t.Parallel()
	at := time.Date(2025, 11, 2, 9, 15, 0, 123_000_000, time.UTC)
	id := V7At(at)
	if id.Version() != 7 {
		t.Fatalf("version %d", id.Version())
	}
	got := V7Time(id)
	if got.Before(at) || got.Sub(at) >= time.Millisecond {
		t.Fatalf("V7Time(V7At(%v)) = %v", at, got)
	}
}

func TestClockMapsRealTimesToSimulated(t *testing.T) {
	t.Parallel()
	real0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	sim0 := time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)
	c := &Clock{realStart: real0, marks: []mark{
		{dbReal: real0, goReal: real0, sim: sim0},
		{dbReal: real0.Add(time.Second), goReal: real0.Add(time.Second), sim: sim0.Add(48 * time.Hour)},
	}}
	if got, want := c.SimForDB(real0.Add(500*time.Millisecond)), sim0.Add(500*time.Millisecond); !got.Equal(want) {
		t.Fatalf("SimForDB = %v, want %v", got, want)
	}
	if got, want := c.SimForDB(real0.Add(1200*time.Millisecond)), sim0.Add(48*time.Hour+200*time.Millisecond); !got.Equal(want) {
		t.Fatalf("SimForDB = %v, want %v", got, want)
	}
	if got := c.SimForDB(real0.Add(-time.Hour)); !got.Equal(sim0) {
		t.Fatalf("a time before the first mark maps to it, got %v", got)
	}
	if c.DuringSeed(real0.Add(-time.Millisecond)) || !c.DuringSeed(real0) {
		t.Fatal("DuringSeed")
	}
	id := V7At(real0.Add(1500 * time.Millisecond))
	if got := c.SimForID(id); got.Before(sim0.Add(48*time.Hour+500*time.Millisecond)) || got.After(sim0.Add(48*time.Hour+501*time.Millisecond)) {
		t.Fatalf("SimForID = %v", got)
	}
}

// a factory's shift: 6:30 to 21:00, moved work opens at 7:00, stepped back work ends at 20:30
var testShift = Shift{Start: 6.5, End: 21, Open: 7, Close: 20.5, Longest: 12 * time.Hour}
