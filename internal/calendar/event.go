// Package calendar parses and serializes the iCalendar (RFC 5545) subset the
// engine uses: a VCALENDAR that holds VEVENT components.
//
// The engine has no iCalendar dependency and this package does not add one. It
// covers the properties the calendar client reads and writes, and nothing else.
package calendar

import "time"

// Status values an event can carry. iCalendar defines these three for a VEVENT.
const (
	StatusConfirmed = "CONFIRMED"
	StatusTentative = "TENTATIVE"
	StatusCancelled = "CANCELLED"
)

// Event is one VEVENT.
//
// AllDay reports that DTSTART carried VALUE=DATE. For an all-day event, End holds
// DTEND as the document wrote it. iCalendar makes an all-day DTEND exclusive: a
// one-day event on 15 November writes DTEND 16 November. This package does not
// convert it. A caller that wants an inclusive last day subtracts one day itself,
// because the conversion is a display choice and the parse must stay faithful to
// the document.
type Event struct {
	UID          string
	Start        time.Time
	End          time.Time
	AllDay       bool
	Title        string
	Description  string
	Location     string
	Organizer    string
	Attendees    []Attendee
	Status       string
	Sequence     int
	LastModified time.Time
}

// Attendee is one ATTENDEE property. Email holds the address with the mailto:
// prefix removed. Name, PartStat and Role hold the CN, PARTSTAT and ROLE
// parameters, empty when the property does not carry them.
type Attendee struct {
	Email    string
	Name     string
	PartStat string
	Role     string
}
