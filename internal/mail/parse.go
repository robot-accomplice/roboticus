package mail

import (
	"encoding/base64"
	"fmt"
	"strings"
)

// parseRawMessage reads a whole message: the two header fields the engine
// needs, the body a reader wants, and the files that came with it.
//
// The body comes from the MIME walk. A multipart message carries the text the
// sender wrote inside a part, so the flat body is the raw MIME source: boundary
// lines, base64, and the markup copy of the same text. The walk reads the part.
// A message the walk cannot read falls back to the flat body, which is what the
// engine showed before.
func parseRawMessage(raw string) (from, subject, body string, attachments []Attachment) {
	from, subject, body, attachments, _ = readRawMessage(raw)
	return from, subject, body, attachments
}

// readRawMessage is parseRawMessage that also returns the parts, for a caller that reads more out
// of them than the body.
func readRawMessage(raw string) (from, subject, body string, attachments []Attachment, parts []Part) {
	header, flat, ok := strings.Cut(raw, "\n\n")
	if !ok {
		header, flat, _ = strings.Cut(raw, "\r\n\r\n")
	}
	from, subject = parseHeaderFields(header)

	parts, _ = Parts(raw)
	body, attachments = readableBody(parts, strings.TrimSpace(flat))
	return from, subject, truncateBody(body), attachments, parts
}

// rawWire rebuilds the CRLF wire form of a message that a line scanner has already split on
// newlines (the POP3 path). Every line of a mail transfer ended in CRLF, so restoring it
// recovers the bytes a DKIM signature covers. Over MaxRawMessageBytes it returns nil, which
// fails closed as unverifiable.
func rawWire(lf string) []byte {
	wire := strings.ReplaceAll(lf, "\n", "\r\n")
	if len(wire) > MaxRawMessageBytes {
		return nil
	}
	return []byte(wire)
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
	return base64.StdEncoding.EncodeToString([]byte(xoauth2SASL(username, accessToken)))
}

// xoauth2SASL is the raw XOAUTH2 initial response. IMAP sends it base64-encoded;
// net/smtp encodes it itself.
func xoauth2SASL(username, accessToken string) string {
	return fmt.Sprintf("user=%s\x01auth=Bearer %s\x01\x01", username, accessToken)
}
