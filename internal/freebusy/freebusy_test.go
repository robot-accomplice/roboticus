package freebusy

import (
	"testing"
	"time"
)

// dubai is the principal's time zone in the first deployment. It holds no
// daylight saving change, which keeps the ordinary tests free of that question.
func dubai(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Dubai")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	return loc
}

// hours parses a setting value the way the engine will.
func hours(t *testing.T, value string) WorkingHours {
	t.Helper()
	w, err := ParseWorkingHours(value)
	if err != nil {
		t.Fatalf("ParseWorkingHours(%q): %v", value, err)
	}
	return w
}

// clock reports a slot boundary as a wall clock time, for a readable failure.
func clock(at time.Time) string {
	return at.Format("Mon 2006-01-02 15:04 MST")
}

// A booked hour inside the working day leaves the hours on each side of it, in
// order. This is the shape of every proposal the assistant makes.
func TestOneBookedHourLeavesTheHoursEachSideOfIt(t *testing.T) {
	loc := dubai(t)
	// 16 November 2026 is a Monday.
	day := func(h, m int) time.Time {
		return time.Date(2026, 11, 16, h, m, 0, 0, loc)
	}

	got := FreeSlots(Request{
		From:     day(0, 0),
		To:       day(23, 59),
		Duration: 30 * time.Minute,
		Limit:    10,
		Location: loc,
		Hours:    hours(t, "Mon-Fri 09:00-17:00"),
		Busy:     []Busy{{Start: day(12, 0), End: day(13, 0)}},
	})

	want := []Slot{
		{Start: day(9, 0), End: day(12, 0)},
		{Start: day(13, 0), End: day(17, 0)},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d slots, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if !got[i].Start.Equal(want[i].Start) || !got[i].End.Equal(want[i].End) {
			t.Errorf("slot %d = %s to %s, want %s to %s",
				i, clock(got[i].Start), clock(got[i].End), clock(want[i].Start), clock(want[i].End))
		}
	}
}

// The cap is the calendar.proposed_slot_count setting. A search that finds more
// free periods returns the cap and no error: a cap is not a failure, and an
// error here would stop the assistant proposing anything at all.
func TestMoreFreePeriodsThanTheCapReturnsTheCap(t *testing.T) {
	loc := dubai(t)
	at := func(day, h int) time.Time {
		return time.Date(2026, 11, day, h, 0, 0, 0, loc)
	}

	got := FreeSlots(Request{
		From:     at(16, 0),
		To:       at(21, 0),
		Duration: time.Hour,
		Limit:    2,
		Location: loc,
		// Each working day is split in two by a lunch break, so five days hold
		// ten free periods.
		Hours: hours(t, "Mon-Fri 09:00-12:00, Mon-Fri 13:00-17:00"),
	})

	if len(got) != 2 {
		t.Fatalf("got %d slots, want the cap of 2: %v", len(got), got)
	}
	if !got[0].Start.Equal(at(16, 9)) {
		t.Errorf("first slot starts %s, want the first free period of the range", clock(got[0].Start))
	}
}

// A day covered by events returns an empty list and no error. The assistant
// must be able to tell the principal there is no room, which is a result and
// not a fault.
func TestADayFullOfEventsReturnsNoSlots(t *testing.T) {
	loc := dubai(t)
	day := func(h int) time.Time {
		return time.Date(2026, 11, 16, h, 0, 0, 0, loc)
	}

	got := FreeSlots(Request{
		From:     day(0),
		To:       day(23),
		Duration: 30 * time.Minute,
		Limit:    10,
		Location: loc,
		Hours:    hours(t, "Mon-Fri 09:00-17:00"),
		Busy: []Busy{
			{Start: day(8), End: day(12)},
			{Start: day(12), End: day(18)},
		},
	})

	if len(got) != 0 {
		t.Errorf("got %d slots, want none: %v", len(got), got)
	}
}

// Every returned time carries the principal's time zone and not UTC. A slot in
// the wrong zone is worse than no slot: the principal accepts a meeting at the
// wrong hour (EA-R44).
func TestReturnedTimesCarryThePrincipalTimeZone(t *testing.T) {
	loc := dubai(t)

	got := FreeSlots(Request{
		// The range is given in UTC, which is what a calendar backend returns.
		From:     time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC),
		To:       time.Date(2026, 11, 16, 20, 0, 0, 0, time.UTC),
		Duration: time.Hour,
		Limit:    5,
		Location: loc,
		Hours:    hours(t, "Mon 09:00-17:00"),
	})

	if len(got) != 1 {
		t.Fatalf("got %d slots, want 1: %v", len(got), got)
	}
	if got[0].Start.Location() != loc {
		t.Errorf("slot starts in %s, want %s", got[0].Start.Location(), loc)
	}
	if h, m, _ := got[0].Start.Clock(); h != 9 || m != 0 {
		t.Errorf("slot starts at %s, want 09:00 for the principal", clock(got[0].Start))
	}
}

// An all day event blocks the whole working day, whatever hours its start and
// end values hold. A date valued event carries no time, so reading its start as
// an instant would leave most of the day looking free.
func TestAnAllDayEventBlocksTheWholeWorkingDay(t *testing.T) {
	loc := dubai(t)
	at := func(day, h int) time.Time {
		return time.Date(2026, 11, day, h, 0, 0, 0, loc)
	}

	got := FreeSlots(Request{
		From:     at(16, 0),
		To:       at(18, 0),
		Duration: time.Hour,
		Limit:    10,
		Location: loc,
		Hours:    hours(t, "Mon-Fri 09:00-17:00"),
		// A one day all day event on 16 November. iCalendar writes the end date
		// as exclusive, so 17 November is still a working day.
		Busy: []Busy{{Start: at(16, 0), End: at(17, 0), AllDay: true}},
	})

	if len(got) != 1 {
		t.Fatalf("got %d slots, want 1: %v", len(got), got)
	}
	if !got[0].Start.Equal(at(17, 9)) {
		t.Errorf("first free slot starts %s, want 17 November at 09:00", clock(got[0].Start))
	}
}

// An all day event blocks the whole date even when its start and end carry a
// time of day. A backend may return a date valued event as an instant in
// another zone, which gives it a clock time. Reading that instant as the start
// of the busy period would leave the morning looking free.
func TestAnAllDayEventWithATimeOfDayStillBlocksTheWholeDay(t *testing.T) {
	loc := dubai(t)
	at := func(day, h int) time.Time {
		return time.Date(2026, 11, day, h, 0, 0, 0, loc)
	}

	got := FreeSlots(Request{
		From:     at(16, 0),
		To:       at(17, 0),
		Duration: time.Hour,
		Limit:    10,
		Location: loc,
		Hours:    hours(t, "Mon-Fri 09:00-17:00"),
		// 10:00 on 16 November, with no end. The event is a whole date, so the
		// clock value in Start names the date and nothing more.
		Busy: []Busy{{Start: at(16, 10), AllDay: true}},
	})

	if len(got) != 0 {
		t.Errorf("got %d slots on an all day event, want none: %v", len(got), got)
	}
}

// A working interval is a wall clock time and not an offset from midnight. On
// the day a zone changes offset the day is 23 or 25 hours long, so adding nine
// hours to midnight does not give 09:00.
func TestAWorkingDayKeepsItsWallClockAcrossADaylightSavingChange(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	// 8 March 2026 is a Sunday and the day the United States moves its clocks
	// forward. The day holds 23 hours.
	from := time.Date(2026, 3, 8, 0, 0, 0, 0, loc)

	got := FreeSlots(Request{
		From:     from,
		To:       from.AddDate(0, 0, 1),
		Duration: time.Hour,
		Limit:    5,
		Location: loc,
		Hours:    hours(t, "Sun 09:00-17:00"),
	})

	if len(got) != 1 {
		t.Fatalf("got %d slots, want 1: %v", len(got), got)
	}
	if h, m, _ := got[0].Start.Clock(); h != 9 || m != 0 {
		t.Errorf("slot starts at %s, want 09:00 on the day the clocks move", clock(got[0].Start))
	}
}

// A free period shorter than the required duration is not a slot. Offering one
// makes the principal accept a meeting that does not fit.
func TestAFreePeriodShorterThanTheDurationIsNotReturned(t *testing.T) {
	loc := dubai(t)
	day := func(h, m int) time.Time {
		return time.Date(2026, 11, 16, h, m, 0, 0, loc)
	}

	got := FreeSlots(Request{
		From:     day(0, 0),
		To:       day(23, 0),
		Duration: time.Hour,
		Limit:    10,
		Location: loc,
		Hours:    hours(t, "Mon 09:00-17:00"),
		// Leaves 09:00 to 09:30, which is half the required duration, and
		// 16:00 to 17:00, which fits.
		Busy: []Busy{{Start: day(9, 30), End: day(16, 0)}},
	})

	if len(got) != 1 {
		t.Fatalf("got %d slots, want 1: %v", len(got), got)
	}
	if !got[0].Start.Equal(day(16, 0)) {
		t.Errorf("slot starts %s, want 16:00: the half hour period was returned", clock(got[0].Start))
	}
}

// A day with no entry is not a working day. The search returns working hours
// only, so a free Saturday is not free time.
func TestADayWithNoEntryIsNotAWorkingDay(t *testing.T) {
	loc := dubai(t)
	// 21 November 2026 is a Saturday.
	from := time.Date(2026, 11, 21, 0, 0, 0, 0, loc)

	got := FreeSlots(Request{
		From:     from,
		To:       from.AddDate(0, 0, 1),
		Duration: time.Hour,
		Limit:    5,
		Location: loc,
		Hours:    hours(t, "Mon-Fri 09:00-17:00"),
	})

	if len(got) != 0 {
		t.Errorf("got %d slots on a Saturday, want none: %v", len(got), got)
	}
}

// An empty setting means the principal has no working hours. Returning the
// whole range instead would propose meetings at any hour of the night.
func TestEmptyWorkingHoursReturnNoSlots(t *testing.T) {
	loc := dubai(t)
	from := time.Date(2026, 11, 16, 0, 0, 0, 0, loc)

	w, err := ParseWorkingHours("")
	if err != nil {
		t.Fatalf("ParseWorkingHours(\"\"): %v", err)
	}
	if !w.IsEmpty() {
		t.Fatalf("an empty setting parsed to %d days of working hours", len(w.days))
	}

	got := FreeSlots(Request{
		From:     from,
		To:       from.AddDate(0, 0, 7),
		Duration: time.Hour,
		Limit:    5,
		Location: loc,
		Hours:    w,
	})
	if len(got) != 0 {
		t.Errorf("got %d slots with no working hours, want none: %v", len(got), got)
	}
}

func TestParseWorkingHoursReadsTheGrammar(t *testing.T) {
	// The working week of the first principal: a short Friday.
	w := hours(t, "Mon-Thu 09:00-13:00, Mon-Thu 14:00-18:00, Fri 09:00-12:30")

	if got := len(w.days[time.Monday]); got != 2 {
		t.Errorf("Monday holds %d intervals, want 2", got)
	}
	if got := w.days[time.Friday]; len(got) != 1 || got[0].start != 9*60 || got[0].end != 12*60+30 {
		t.Errorf("Friday = %v, want one interval of 09:00 to 12:30", got)
	}
	if got := len(w.days[time.Saturday]); got != 0 {
		t.Errorf("Saturday holds %d intervals, want none", got)
	}
}

// A day range walks forward and may cross the end of the week, so a weekend is
// written Sat-Sun and not as two entries.
func TestADayRangeMayCrossTheEndOfTheWeek(t *testing.T) {
	w := hours(t, "Sat-Sun 10:00-14:00")

	for _, day := range []time.Weekday{time.Saturday, time.Sunday} {
		if len(w.days[day]) != 1 {
			t.Errorf("%s holds %d intervals, want 1", day, len(w.days[day]))
		}
	}
	if len(w.days[time.Monday]) != 0 {
		t.Errorf("Monday holds %d intervals, want none", len(w.days[time.Monday]))
	}
}

func TestParseWorkingHoursRejectsABadValue(t *testing.T) {
	for _, value := range []string{
		"Mon",                              // no time range
		"Noneday 09:00-17:00",              // not a day
		"Mon 9-17",                         // not HH:MM
		"Mon 25:00-26:00",                  // not an hour of the day
		"Mon 09:00-09:00",                  // ends when it starts
		"Mon 17:00-09:00",                  // ends before it starts
		"Mon 09:00-13:00, Mon 12:00-18:00", // two intervals that overlap
	} {
		if _, err := ParseWorkingHours(value); err == nil {
			t.Errorf("ParseWorkingHours(%q) returned no error", value)
		}
	}
}
