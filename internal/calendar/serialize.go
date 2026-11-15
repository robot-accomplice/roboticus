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
		writeFolded(&b, "ORGANIZER:mailto:"+sanitizeAddress(ev.Organizer))
	}
	for _, attendee := range ev.Attendees {
		writeFolded(&b, formatAttendee(attendee))
	}
	if ev.Status != "" {
		writeFolded(&b, "STATUS:"+sanitizeToken(ev.Status))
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
		b.WriteString(";ROLE=" + sanitizeToken(attendee.Role))
	}
	if attendee.PartStat != "" {
		b.WriteString(";PARTSTAT=" + sanitizeToken(attendee.PartStat))
	}
	b.WriteString(":mailto:" + sanitizeAddress(attendee.Email))
	return b.String()
}

// sanitizeToken keeps only the characters an iCalendar enumerated value may
// hold. STATUS, ROLE and PARTSTAT are tokens and not TEXT, so they carry no
// escape: a colon or a semicolon in one of them would read as structure. The
// value is upper cased, which is the form the parse compares against.
func sanitizeToken(value string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-':
			return r
		case r >= 'a' && r <= 'z':
			return r - ('a' - 'A')
		}
		return -1
	}, value)
}

// sanitizeAddress keeps only the characters a mailto: value may hold. An address
// is not TEXT and carries no escape, so a delimiter inside one would read as a
// new parameter or a new value. An address that reaches here from an inbound
// invitation is untrusted (EA-R17).
func sanitizeAddress(value string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case ':', ';', ',', '"', ' ', '\t', '\r', '\n':
			return -1
		}
		return r
	}, value)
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
	b.WriteString(foldLine(stripLineBreaks(line)))
	b.WriteString(crlf)
}

// stripLineBreaks removes CR and LF from a finished content line. This is the
// one place every line passes through, so it is the one place the guard belongs.
//
// A line break inside a value would end the line early, and the rest of the
// value would reach the server as a property of its own. That is the write side
// of the defect the parse was designed against: content deciding structure.
// escapeText already encodes a break inside a TEXT value, so a break that
// arrives here came from a value that is not TEXT and has no encoding for one.
// The character is dropped.
func stripLineBreaks(line string) string {
	if !strings.ContainsAny(line, "\r\n") {
		return line
	}
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, line)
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
