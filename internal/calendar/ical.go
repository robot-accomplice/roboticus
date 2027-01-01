// Package calendar is the CalDAV client: it reads and writes events on a calendar server.
//
// The iCalendar text format is in roboticus/internal/ical, which has no network code. A package that
// only parses calendar text imports ical, so it does not take on net/http. internal/mail reads
// inbound invitations this way, and internal/db imports mail (the db ForbidTransitive net/http rule in internal/archfitness).
// The names below keep the calendar API as it was for the callers of this package.
package calendar

import (
	"time"

	"roboticus/internal/ical"
)

// Event is one VEVENT. See ical.Event.
type Event = ical.Event

// Attendee is one ATTENDEE property. See ical.Attendee.
type Attendee = ical.Attendee

// Status values an event can carry. See ical.
const (
	StatusConfirmed = ical.StatusConfirmed
	StatusTentative = ical.StatusTentative
	StatusCancelled = ical.StatusCancelled
)

// ParseCalendar parses a VCALENDAR document. See ical.ParseCalendar.
func ParseCalendar(text string, floating *time.Location) ([]Event, error) {
	return ical.ParseCalendar(text, floating)
}

// SerializeCalendar writes events as one VCALENDAR document. See ical.SerializeCalendar.
func SerializeCalendar(events ...Event) string { return ical.SerializeCalendar(events...) }
