package ical

import (
	"fmt"
	"strings"
)

// SetPartStat rewrites the PARTSTAT parameter of every ATTENDEE line that names
// the identity, and returns the document with every other line unchanged.
//
// The document is unfolded and folded again, so the fold points may move. A fold
// point carries no meaning: RFC 5545 defines it as whitespace a reader removes.
// The content lines themselves are passed through as they were read.
//
// An identity that appears on no line is an error. A reply that wrote nothing
// and reported success would leave the organizer waiting for an answer the
// engine believes it sent.
func SetPartStat(document, identity, partstat string) (string, error) {
	var b strings.Builder
	changed := false

	for _, line := range unfold(document) {
		cl, ok := splitContentLine(line)
		if ok && cl.name == "ATTENDEE" && strings.EqualFold(TrimMailto(cl.value), identity) {
			line = withPartStat(line, partstat)
			changed = true
		}
		b.WriteString(foldLine(line))
		b.WriteString(crlf)
	}

	if !changed {
		return "", fmt.Errorf("the resource names no attendee %q", identity)
	}
	return b.String(), nil
}

// withPartStat replaces the PARTSTAT parameter of one content line, or adds it
// when the line carries none. The name, the other parameters and the value are
// left as they were written, quoting included.
func withPartStat(line, partstat string) string {
	colon := unquotedColon(line)
	if colon < 0 {
		return line
	}

	parts := splitUnquoted(line[:colon], ';')
	rebuilt := make([]string, 0, len(parts)+1)
	replaced := false
	for _, part := range parts {
		key, _, ok := strings.Cut(part, "=")
		if ok && strings.EqualFold(strings.TrimSpace(key), "PARTSTAT") {
			if replaced {
				continue
			}
			part = "PARTSTAT=" + partstat
			replaced = true
		}
		rebuilt = append(rebuilt, part)
	}
	if !replaced {
		rebuilt = append(rebuilt, "PARTSTAT="+partstat)
	}
	return strings.Join(rebuilt, ";") + line[colon:]
}
