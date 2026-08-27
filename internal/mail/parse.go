package mail

import (
	"encoding/base64"
	"fmt"
	"strings"
)

func parseRawMessage(raw string) (from, subject, body string) {
	header, body, ok := strings.Cut(raw, "\n\n")
	if !ok {
		header, body, _ = strings.Cut(raw, "\r\n\r\n")
	}
	from, subject = parseHeaderFields(header)
	return from, subject, truncateBody(strings.TrimSpace(body))
}

// parseHeaderFields returns the FIRST From: and Subject: headers.
//
// RFC 5322 permits exactly one of each. This loop had no break, so the LAST
// occurrence won: a message carrying a second From: was attributed to the appended
// value, while any upstream relay that validated the message inspected the first.
// The two disagreed, and the disagreement was the attacker's to choose.
func parseHeaderFields(header string) (from, subject string) {
	haveFrom, haveSubject := false, false
	for _, line := range strings.Split(header, "\n") {
		lower := strings.ToLower(line)
		if !haveFrom && strings.HasPrefix(lower, "from:") {
			from = strings.TrimSpace(line[5:])
			haveFrom = true
		}
		if !haveSubject && strings.HasPrefix(lower, "subject:") {
			subject = strings.TrimSpace(line[8:])
			haveSubject = true
		}
	}
	return from, subject
}

func BuildXOAuth2Token(username, accessToken string) string {
	sasl := fmt.Sprintf("user=%s\x01auth=Bearer %s\x01\x01", username, accessToken)
	return base64.StdEncoding.EncodeToString([]byte(sasl))
}
