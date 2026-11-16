package calendar

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// contentLine is one unfolded iCalendar line split into its three parts.
type contentLine struct {
	name   string
	params map[string]string
	value  string
}

// ParseCalendar parses a VCALENDAR document and returns its VEVENT components.
//
// floating is the location for a date-time that carries no Z suffix and no TZID.
// iCalendar calls such a value floating: it names a wall clock time with no zone,
// so the reader supplies one. Pass the principal's time zone (EA-R44). A nil
// floating means UTC.
//
// The parse is structural. It unfolds the document, splits every line into a
// property name, its parameters and its value, and only ends a component on a
// line whose property name is END. A DESCRIPTION that holds the text END:VEVENT
// is a value, not a line, so it cannot end the event. The mail simulator showed
// the opposite case: a parser that searches the raw text for a marker lets
// content decide where the message stops.
func ParseCalendar(text string, floating *time.Location) ([]Event, error) {
	if floating == nil {
		floating = time.UTC
	}

	var events []Event
	var current *Event
	nested := 0

	for _, line := range unfold(text) {
		cl, ok := splitContentLine(line)
		if !ok {
			continue
		}

		switch cl.name {
		case "BEGIN":
			if current == nil {
				if strings.EqualFold(strings.TrimSpace(cl.value), "VEVENT") {
					current = &Event{}
				}
				continue
			}
			// A component inside the event, such as VALARM. Its properties are
			// not the event's, and its END is not the event's END.
			nested++
			continue
		case "END":
			if current == nil {
				continue
			}
			if nested > 0 {
				nested--
				continue
			}
			if strings.EqualFold(strings.TrimSpace(cl.value), "VEVENT") {
				events = append(events, *current)
				current = nil
			}
			continue
		}

		if current == nil || nested > 0 {
			continue
		}
		if err := applyProperty(current, cl, floating); err != nil {
			return nil, err
		}
	}

	if current != nil {
		return nil, fmt.Errorf("calendar: a VEVENT has no END:VEVENT line")
	}
	return events, nil
}

// unfold joins every continuation line to the line before it. RFC 5545 folds a
// long line by inserting CRLF and one space or tab, so a line that starts with
// either is a continuation and never a property.
//
// Each logical line is built in one strings.Builder. Appending to the last
// element of a slice instead would copy the whole line for every continuation,
// so a document of N folded segments would cost N squared bytes of copying. The
// document comes from a remote server, which makes that cost the server's to
// choose. The transport caps the body size; this function removes the
// amplification.
func unfold(text string) []string {
	raw := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(raw))

	var logical strings.Builder
	started := false
	for _, line := range raw {
		line = strings.TrimSuffix(line, "\r")
		if started && len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
			logical.WriteString(line[1:])
			continue
		}
		if started {
			out = append(out, logical.String())
			logical.Reset()
		}
		logical.WriteString(line)
		started = true
	}
	if started {
		out = append(out, logical.String())
	}
	return out
}

// splitContentLine splits NAME;PARAM=value:value into its parts. The colon that
// ends the name and parameters is the first colon outside a quoted parameter
// value: a quoted value may hold a colon, as in a URI parameter.
func splitContentLine(line string) (contentLine, bool) {
	colon := unquotedColon(line)
	if colon <= 0 {
		return contentLine{}, false
	}

	parts := splitUnquoted(line[:colon], ';')
	name := strings.ToUpper(strings.TrimSpace(parts[0]))
	if name == "" {
		return contentLine{}, false
	}

	params := make(map[string]string, len(parts)-1)
	for _, part := range parts[1:] {
		key, value, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		params[strings.ToUpper(strings.TrimSpace(key))] = strings.Trim(strings.TrimSpace(value), `"`)
	}
	return contentLine{name: name, params: params, value: line[colon+1:]}, true
}

// unquotedColon returns the index of the colon that ends the name and the
// parameters of a content line, or -1 when the line carries none. It is the one
// place that boundary is found, so the parse and the reply rewrite cannot
// disagree about where the parameters of a line end.
func unquotedColon(line string) int {
	quoted := false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '"':
			quoted = !quoted
		case ':':
			if !quoted {
				return i
			}
		}
	}
	return -1
}

func splitUnquoted(s string, sep byte) []string {
	var out []string
	quoted := false
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			quoted = !quoted
		case sep:
			if !quoted {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

func applyProperty(ev *Event, cl contentLine, floating *time.Location) error {
	switch cl.name {
	case "UID":
		ev.UID = unescapeText(cl.value)
	case "SUMMARY":
		ev.Title = unescapeText(cl.value)
	case "DESCRIPTION":
		ev.Description = unescapeText(cl.value)
	case "LOCATION":
		ev.Location = unescapeText(cl.value)
	case "STATUS":
		ev.Status = strings.ToUpper(strings.TrimSpace(cl.value))
	case "ORGANIZER":
		ev.Organizer = trimMailto(cl.value)
	case "ATTENDEE":
		ev.Attendees = append(ev.Attendees, Attendee{
			Email:    trimMailto(cl.value),
			Name:     unescapeText(cl.params["CN"]),
			PartStat: strings.ToUpper(cl.params["PARTSTAT"]),
			Role:     strings.ToUpper(cl.params["ROLE"]),
		})
	case "SEQUENCE":
		n, err := strconv.Atoi(strings.TrimSpace(cl.value))
		if err != nil {
			return fmt.Errorf("calendar: SEQUENCE %q is not a number", strings.TrimSpace(cl.value))
		}
		ev.Sequence = n
	case "DTSTART":
		start, allDay, err := parseTimeValue(cl, floating)
		if err != nil {
			return err
		}
		ev.Start, ev.AllDay = start, allDay
	case "DTEND":
		end, _, err := parseTimeValue(cl, floating)
		if err != nil {
			return err
		}
		ev.End = end
	case "LAST-MODIFIED":
		modified, _, err := parseTimeValue(cl, floating)
		if err != nil {
			return err
		}
		ev.LastModified = modified
	}
	return nil
}

// parseTimeValue reads a DATE or a DATE-TIME. It reports whether the value was a
// date, which is how iCalendar marks an all-day event.
func parseTimeValue(cl contentLine, floating *time.Location) (time.Time, bool, error) {
	raw := strings.TrimSpace(cl.value)

	if strings.EqualFold(cl.params["VALUE"], "DATE") || (len(raw) == 8 && !strings.ContainsAny(raw, "Tt")) {
		// A date carries no zone. It is read in the floating location so that
		// "15 November" means that day for the principal, not for UTC.
		parsed, err := time.ParseInLocation("20060102", raw, floating)
		if err != nil {
			return time.Time{}, false, fmt.Errorf("calendar: %s date %q is not valid", cl.name, raw)
		}
		return parsed, true, nil
	}

	if strings.HasSuffix(raw, "Z") {
		parsed, err := time.ParseInLocation("20060102T150405Z", raw, time.UTC)
		if err != nil {
			return time.Time{}, false, fmt.Errorf("calendar: %s time %q is not valid", cl.name, raw)
		}
		return parsed, false, nil
	}

	loc, err := locationFor(cl, floating)
	if err != nil {
		return time.Time{}, false, err
	}
	parsed, err := time.ParseInLocation("20060102T150405", raw, loc)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("calendar: %s time %q is not valid", cl.name, raw)
	}
	return parsed, false, nil
}

// locationFor resolves the TZID parameter. An unknown TZID is an error and not a
// fall back to the floating location. A zone this host cannot load would place
// the meeting at the wrong moment, and a wrong time that looks right is worse
// than a read that stops. The caller decides what to do with the event.
func locationFor(cl contentLine, floating *time.Location) (*time.Location, error) {
	tzid := strings.TrimSpace(cl.params["TZID"])
	if tzid == "" {
		return floating, nil
	}
	loc, err := time.LoadLocation(tzid)
	if err != nil {
		return nil, fmt.Errorf("calendar: %s names time zone %q, which this host cannot resolve", cl.name, tzid)
	}
	return loc, nil
}

// unescapeText reverses the iCalendar TEXT escapes: \n and \N for a newline, and
// a backslash before a comma, a semicolon or another backslash.
func unescapeText(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n', 'N':
			b.WriteByte('\n')
		case ',', ';', '\\':
			b.WriteByte(s[i])
		default:
			b.WriteByte('\\')
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func trimMailto(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 7 && strings.EqualFold(value[:7], "mailto:") {
		return value[7:]
	}
	return value
}
