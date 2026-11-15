package calendar

import (
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// lineOctetLimit is the RFC 5545 content line limit, counted in octets and not
	// in characters.
	lineOctetLimit = 75

	crlf   = "\r\n"
	prodID = "-//Outrider Labs//kopos//EN"
)

// SerializeCalendar wraps the events in a VCALENDAR document, ready for a write.
func SerializeCalendar(events ...Event) string {
	var b strings.Builder
	writeFolded(&b, "BEGIN:VCALENDAR")
	writeFolded(&b, "VERSION:2.0")
	writeFolded(&b, "PRODID:"+prodID)
	for _, ev := range events {
		b.WriteString(SerializeEvent(ev))
	}
	writeFolded(&b, "END:VCALENDAR")
	return b.String()
}

// SerializeEvent writes one VEVENT component, with every line folded.
//
// A timed DTSTART and DTEND are written in UTC. iCalendar can name a zone with
// TZID, but a TZID is only valid against a VTIMEZONE component that defines it,
// and this package writes no VTIMEZONE. UTC names the same instant with nothing
// for the server to resolve. An all-day value carries no zone and is written as
// the date it holds.
func SerializeEvent(ev Event) string {
	var b strings.Builder
	writeFolded(&b, "BEGIN:VEVENT")

	if ev.UID != "" {
		writeFolded(&b, "UID:"+escapeText(ev.UID))
	}
	if !ev.Start.IsZero() {
		writeFolded(&b, formatTimeProperty("DTSTART", ev.Start, ev.AllDay))
	}
	if !ev.End.IsZero() {
		writeFolded(&b, formatTimeProperty("DTEND", ev.End, ev.AllDay))
	}
	if ev.Title != "" {
		writeFolded(&b, "SUMMARY:"+escapeText(ev.Title))
	}
	if ev.Description != "" {
		writeFolded(&b, "DESCRIPTION:"+escapeText(ev.Description))
	}
	if ev.Location != "" {
		writeFolded(&b, "LOCATION:"+escapeText(ev.Location))
	}
	if ev.Organizer != "" {
		writeFolded(&b, "ORGANIZER:mailto:"+ev.Organizer)
	}
	for _, attendee := range ev.Attendees {
		writeFolded(&b, formatAttendee(attendee))
	}
	if ev.Status != "" {
		writeFolded(&b, "STATUS:"+ev.Status)
	}
	if ev.Sequence > 0 {
		writeFolded(&b, "SEQUENCE:"+strconv.Itoa(ev.Sequence))
	}
	if !ev.LastModified.IsZero() {
		writeFolded(&b, "LAST-MODIFIED:"+ev.LastModified.UTC().Format("20060102T150405Z"))
	}

	writeFolded(&b, "END:VEVENT")
	return b.String()
}

func formatTimeProperty(name string, value time.Time, allDay bool) string {
	if allDay {
		return name + ";VALUE=DATE:" + value.Format("20060102")
	}
	return name + ":" + value.UTC().Format("20060102T150405Z")
}

func formatAttendee(attendee Attendee) string {
	var b strings.Builder
	b.WriteString("ATTENDEE")
	if attendee.Name != "" {
		// A CN can hold a comma or a colon, so it is quoted. The parser reads a
		// quoted parameter value as one value, colon and all.
		b.WriteString(`;CN="` + escapeParamValue(attendee.Name) + `"`)
	}
	if attendee.Role != "" {
		b.WriteString(";ROLE=" + attendee.Role)
	}
	if attendee.PartStat != "" {
		b.WriteString(";PARTSTAT=" + attendee.PartStat)
	}
	b.WriteString(":mailto:" + attendee.Email)
	return b.String()
}

// escapeParamValue removes the characters a quoted parameter value may not hold.
// RFC 5545 gives no escape inside a quoted string, so a double quote and the
// control characters are dropped rather than encoded.
func escapeParamValue(value string) string {
	return strings.Map(func(r rune) rune {
		if r == '"' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, value)
}

// escapeText applies the iCalendar TEXT escapes. The backslash is replaced first:
// replacing it later would also escape the backslashes the other rules just
// wrote, and every value would gain one backslash on each round trip.
func escapeText(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, ";", `\;`)
	value = strings.ReplaceAll(value, ",", `\,`)
	value = strings.ReplaceAll(value, "\r\n", `\n`)
	value = strings.ReplaceAll(value, "\n", `\n`)
	value = strings.ReplaceAll(value, "\r", `\n`)
	return value
}

func writeFolded(b *strings.Builder, line string) {
	b.WriteString(foldLine(line))
	b.WriteString(crlf)
}

// foldLine breaks a line at the octet limit. The break never falls inside a UTF-8
// rune: a split rune would reach the server as two invalid bytes, and the value
// would not survive the round trip.
func foldLine(line string) string {
	if len(line) <= lineOctetLimit {
		return line
	}
	var b strings.Builder
	octets := 0
	for _, r := range line {
		size := utf8.RuneLen(r)
		if octets+size > lineOctetLimit {
			b.WriteString(crlf + " ")
			// The leading space of a folded line is one of its octets.
			octets = 1
		}
		b.WriteRune(r)
		octets += size
	}
	return b.String()
}
