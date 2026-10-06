package mail

import "testing"

// RFC 5322 permits exactly one From: header. parseHeaderFields looped every header
// line with no break, so the LAST From: won. That defeats any upstream filter that
// validated the first one: an attacker appends a second From: and the value this
// process acts on is not the value anything else inspected.
//
// The first header wins now, matching what a validating relay would have checked.
func TestFirstFromHeaderWinsWhenAMessageCarriesTwo(t *testing.T) {
	header := "From: real@example.com\nSubject: hello\nFrom: attacker@evil.example\n"
	from, _ := parseHeaderFields(header)
	if from != "real@example.com" {
		t.Fatalf("from = %q, want the FIRST From: header; a later one must not override it", from)
	}
}

// Same defect, same shape, on the subject line.
func TestFirstSubjectHeaderWins(t *testing.T) {
	header := "Subject: real subject\nFrom: a@example.com\nSubject: injected\n"
	_, subject := parseHeaderFields(header)
	if subject != "real subject" {
		t.Fatalf("subject = %q, want the first Subject: header", subject)
	}
}

// The ordinary single-header case must be untouched.
func TestSingleHeadersParseNormally(t *testing.T) {
	from, subject := parseHeaderFields("From: a@example.com\nSubject: hi\n")
	if from != "a@example.com" || subject != "hi" {
		t.Fatalf("from=%q subject=%q, want a@example.com/hi", from, subject)
	}
}
