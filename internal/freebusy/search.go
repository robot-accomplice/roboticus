package freebusy

import "time"

// Busy is one interval the principal is not free.
//
// This package takes its own interval type and not a calendar event. A free time
// search has no business knowing how an event was encoded, and an interval keeps
// the search usable by any calendar backend.
//
// AllDay reports that the interval came from a date valued event. An all day
// event blocks every working minute of every date it covers, whatever hours its
// Start and End hold.
type Busy struct {
	Start  time.Time
	End    time.Time
	AllDay bool
}

// Slot is one free period inside working hours.
type Slot struct {
	Start time.Time
	End   time.Time
}

// Request holds the inputs of a free time search.
//
// Location is the principal's time zone (EA-R44). Every returned time carries
// it. A slot in the wrong time zone is worse than no slot, because the principal
// accepts a meeting at the wrong hour.
//
// Limit is the most slots to return. It is the calendar.proposed_slot_count
// setting. A search that finds more free periods returns the first Limit of
// them and no error, because a cap is not a failure.
type Request struct {
	From     time.Time
	To       time.Time
	Duration time.Duration
	Limit    int
	Location *time.Location
	Hours    WorkingHours
	Busy     []Busy
}

// FreeSlots returns the free periods inside working hours, in time order.
//
// A period is returned only when it is at least Duration long. The period is
// returned whole and is not cut into pieces of exactly Duration: the principal
// chooses the start inside it, and a list of overlapping fixed length pieces
// would hide how much room each one has.
func FreeSlots(req Request) []Slot {
	loc := req.Location
	if loc == nil {
		loc = time.UTC
	}
	// The IsEmpty test is an early exit and not a guard. A principal with no
	// working hours yields no working period on any date, so the loop below
	// returns nothing either way. It is here to stop the walk over a long range.
	if req.Limit <= 0 || !req.To.After(req.From) || req.Hours.IsEmpty() {
		return nil
	}

	from := req.From.In(loc)
	to := req.To.In(loc)

	var out []Slot
	day := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc)
	for !day.After(to) {
		free := workingPeriods(day, req.Hours, loc, from, to)
		for _, b := range req.Busy {
			start, end := busyRange(b, loc)
			free = subtract(free, start, end)
		}
		for _, slot := range free {
			if slot.End.Sub(slot.Start) < req.Duration {
				continue
			}
			out = append(out, slot)
			if len(out) == req.Limit {
				return out
			}
		}
		day = day.AddDate(0, 0, 1)
	}
	return out
}

// workingPeriods builds the day's working intervals as times in loc, clipped to
// the requested range.
//
// Each interval is built with time.Date and not by adding a duration to
// midnight. A day that crosses a time zone offset change is 23 or 25 hours long,
// so adding nine hours to midnight on that day does not give 09:00. The setting
// names a wall clock time, so the wall clock is what is constructed.
func workingPeriods(day time.Time, hours WorkingHours, loc *time.Location, from, to time.Time) []Slot {
	var out []Slot
	for _, iv := range hours.days[day.Weekday()] {
		start := time.Date(day.Year(), day.Month(), day.Day(), iv.start/60, iv.start%60, 0, 0, loc)
		end := time.Date(day.Year(), day.Month(), day.Day(), iv.end/60, iv.end%60, 0, 0, loc)
		if start.Before(from) {
			start = from
		}
		if end.After(to) {
			end = to
		}
		if end.After(start) {
			out = append(out, Slot{Start: start, End: end})
		}
	}
	return out
}

// busyRange reports the instants one busy interval covers.
//
// An all day event covers whole dates in the principal's time zone. iCalendar
// writes an all day end date as exclusive, so the end date itself is not
// blocked. An all day event with no end blocks its start date alone.
func busyRange(b Busy, loc *time.Location) (time.Time, time.Time) {
	if !b.AllDay {
		return b.Start, b.End
	}

	start := b.Start.In(loc)
	start = time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)

	end := start.AddDate(0, 0, 1)
	if !b.End.IsZero() {
		stop := b.End.In(loc)
		stop = time.Date(stop.Year(), stop.Month(), stop.Day(), 0, 0, 0, 0, loc)
		if stop.After(end) {
			end = stop
		}
	}
	return start, end
}

// subtract removes one busy interval from every free period it overlaps.
func subtract(free []Slot, start, end time.Time) []Slot {
	if !end.After(start) {
		return free
	}

	out := make([]Slot, 0, len(free)+1)
	for _, slot := range free {
		if !start.Before(slot.End) || !end.After(slot.Start) {
			out = append(out, slot)
			continue
		}
		if start.After(slot.Start) {
			out = append(out, Slot{Start: slot.Start, End: start})
		}
		if end.Before(slot.End) {
			out = append(out, Slot{Start: end, End: slot.End})
		}
	}
	return out
}
