// Package freebusy finds the free time in a principal's working day.
//
// The search is a pure function. It takes busy intervals, the working hours and
// the principal's time zone, and returns free slots. It holds no send path, so
// the cap and the ordering can be tested without a channel (EA-R14).
package freebusy

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// WorkingHours is the parsed form of the working hours setting. The executive
// assistant stores it as calendar.working_hours and the project manager as
// working_hours. Both hold the same grammar, so both read it with this parser.
//
// The grammar is a comma separated list of entries. Each entry is a day
// specification, then a space, then a time range:
//
//	Mon-Thu 09:00-17:00, Fri 09:00-12:00
//
// A day specification is one day (Mon) or a range of days (Mon-Fri). A range
// walks forward and may cross the end of the week, so Sat-Sun is two days. Name
// a day more than once to give it split intervals, which is how a lunch break is
// written:
//
//	Mon-Fri 09:00-12:30, Mon-Fri 13:30-18:00
//
// A day with no entry is not a working day. An empty string means the principal
// has no working hours, and a search against it returns no slots. Times are 24
// hour and are wall clock times in the principal's time zone.
type WorkingHours struct {
	days map[time.Weekday][]interval
}

// interval is one working period, held as minutes from midnight. Minutes and
// not a time: the same "09:00" must mean 09:00 on every date, including the two
// days a year a time zone changes offset.
type interval struct {
	start int
	end   int
}

// IsEmpty reports that no day holds a working interval.
func (w WorkingHours) IsEmpty() bool {
	return len(w.days) == 0
}

var dayNames = map[string]time.Weekday{
	"sun": time.Sunday,
	"mon": time.Monday,
	"tue": time.Tuesday,
	"wed": time.Wednesday,
	"thu": time.Thursday,
	"fri": time.Friday,
	"sat": time.Saturday,
}

// ParseWorkingHours reads the setting value. An empty value is not an error: it
// says the principal has no working hours, which is a state the engine must be
// able to hold before the setting is configured.
func ParseWorkingHours(value string) (WorkingHours, error) {
	w := WorkingHours{days: make(map[time.Weekday][]interval)}

	for _, entry := range strings.Split(value, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}

		fields := strings.Fields(entry)
		if len(fields) != 2 {
			return WorkingHours{}, fmt.Errorf("freebusy: working hours entry %q is not a day and a time range", entry)
		}

		days, err := parseDaySpec(fields[0])
		if err != nil {
			return WorkingHours{}, err
		}
		iv, err := parseTimeRange(fields[1])
		if err != nil {
			return WorkingHours{}, err
		}
		for _, day := range days {
			w.days[day] = append(w.days[day], iv)
		}
	}

	for day, list := range w.days {
		sort.Slice(list, func(i, j int) bool { return list[i].start < list[j].start })
		// Two intervals that overlap would return the same free minute twice,
		// and the principal would be offered one slot inside another. The value
		// is a setting somebody wrote, so the error names the day.
		for i := 1; i < len(list); i++ {
			if list[i].start < list[i-1].end {
				return WorkingHours{}, fmt.Errorf("freebusy: working hours for %s hold two intervals that overlap", day)
			}
		}
	}
	return w, nil
}

// parseDaySpec reads "Mon" or "Mon-Fri". A range walks forward from the first
// day to the last, so Sat-Sun crosses the end of the week and gives two days.
func parseDaySpec(spec string) ([]time.Weekday, error) {
	first, last, isRange := strings.Cut(spec, "-")

	start, ok := dayNames[strings.ToLower(strings.TrimSpace(first))]
	if !ok {
		return nil, fmt.Errorf("freebusy: %q is not a day name", first)
	}
	if !isRange {
		return []time.Weekday{start}, nil
	}

	end, ok := dayNames[strings.ToLower(strings.TrimSpace(last))]
	if !ok {
		return nil, fmt.Errorf("freebusy: %q is not a day name", last)
	}

	days := []time.Weekday{start}
	for day := start; day != end; {
		day = (day + 1) % 7
		days = append(days, day)
	}
	return days, nil
}

// parseTimeRange reads "09:00-17:00" into minutes from midnight.
func parseTimeRange(spec string) (interval, error) {
	from, to, ok := strings.Cut(spec, "-")
	if !ok {
		return interval{}, fmt.Errorf("freebusy: %q is not a time range", spec)
	}

	start, err := parseClock(from)
	if err != nil {
		return interval{}, err
	}
	end, err := parseClock(to)
	if err != nil {
		return interval{}, err
	}
	// An end at or before the start would describe a working period that runs
	// backwards or holds no time. Neither can produce a slot, so it is an error
	// in the setting rather than a day with nothing in it.
	if end <= start {
		return interval{}, fmt.Errorf("freebusy: time range %q does not end after it starts", spec)
	}
	return interval{start: start, end: end}, nil
}

// parseClock reads HH:MM and returns minutes from midnight.
func parseClock(value string) (int, error) {
	value = strings.TrimSpace(value)
	hourText, minuteText, ok := strings.Cut(value, ":")
	if !ok {
		return 0, fmt.Errorf("freebusy: time %q is not HH:MM", value)
	}

	hour, err := strconv.Atoi(hourText)
	if err != nil || hour < 0 || hour > 23 {
		return 0, fmt.Errorf("freebusy: time %q does not hold an hour from 0 to 23", value)
	}
	minute, err := strconv.Atoi(minuteText)
	if err != nil || minute < 0 || minute > 59 {
		return 0, fmt.Errorf("freebusy: time %q does not hold a minute from 0 to 59", value)
	}
	return hour*60 + minute, nil
}
