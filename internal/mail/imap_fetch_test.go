package mail

import (
	"strings"
	"testing"
)

// fakeIMAPScanner replays a canned server response line by line.
type fakeIMAPScanner struct {
	lines []string
	i     int
	text  string
}

func (s *fakeIMAPScanner) Scan() bool {
	if s.i >= len(s.lines) {
		return false
	}
	s.text = s.lines[s.i]
	s.i++
	return true
}

func (s *fakeIMAPScanner) Text() string { return s.text }

// fakeIMAPWriter records what the client sent. strings.Builder already has the
// WriteString signature imapConn wants, so only Flush is added.
type fakeIMAPWriter struct{ strings.Builder }

func (w *fakeIMAPWriter) Flush() error { return nil }

// fakeIMAP builds a connection over a canned FETCH response.
//
// The response markers are the ones readFetchResponse keys on: a line holding
// HEADER.FIELDS opens the header block, a line holding BODY[TEXT] opens the
// body block, a bare ")" closes, and the tagged OK ends the response.
func fakeIMAP(header, body []string) (*imapConn, *fakeIMAPWriter) {
	lines := []string{"* 1 FETCH (BODY[HEADER.FIELDS (FROM SUBJECT)] {1}"}
	lines = append(lines, header...)
	lines = append(lines, " BODY[TEXT] {1}")
	lines = append(lines, body...)
	lines = append(lines, ")", "A001 OK FETCH completed")

	w := &fakeIMAPWriter{}
	return &imapConn{
		conn:    fakeIMAPCloser{},
		scanner: &fakeIMAPScanner{lines: lines},
		writer:  w,
	}, w
}

type fakeIMAPCloser struct{}

func (fakeIMAPCloser) Close() error { return nil }

// multipartFixture is a message whose readable body is in the second part.
//
// The header block ends with the blank line the server sends, and the body
// holds a blank line between each part header and its content. Both are why
// the walk is entered through partsFrom: a cut on the first blank line of a
// joined message would read the first part header as the message header.
func multipartFixture() (header, body []string) {
	header = []string{
		"From: sender@example.com",
		"Subject: Quarterly report",
		`Content-Type: multipart/alternative; boundary="b1"`,
		"",
	}
	body = []string{
		"--b1",
		"Content-Type: text/html; charset=utf-8",
		"",
		"<p>markup body</p>",
		"--b1",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"plain body",
		"--b1--",
	}
	return header, body
}

// The FETCH command must ask for Content-Type. Without it the server returns a
// header block with no content type, the walk reads the message as text/plain,
// and every body below is the flat MIME source again. No other test fails if
// the field list loses this entry, so this test is the one that holds it.
func TestImapFetchAsksForTheMIMEHeaderFields(t *testing.T) {
	c, w := fakeIMAP(multipartFixture())
	if _, _, _, _, err := imapFetch(c, 7); err != nil {
		t.Fatalf("imapFetch: %v", err)
	}
	cmd := w.String()
	if !strings.Contains(cmd, "CONTENT-TYPE") {
		t.Errorf("fetch command = %q, want it to request CONTENT-TYPE", cmd)
	}
	if !strings.Contains(cmd, "CONTENT-TRANSFER-ENCODING") {
		t.Errorf("fetch command = %q, want it to request CONTENT-TRANSFER-ENCODING", cmd)
	}
}

func TestImapFetchPeekAsksForTheMIMEHeaderFields(t *testing.T) {
	c, w := fakeIMAP(multipartFixture())
	if _, _, _, _, err := imapFetchPeek(c, 7); err != nil {
		t.Fatalf("imapFetchPeek: %v", err)
	}
	cmd := w.String()
	if !strings.Contains(cmd, "CONTENT-TYPE") {
		t.Errorf("peek command = %q, want it to request CONTENT-TYPE", cmd)
	}
	if !strings.Contains(cmd, "BODY.PEEK") {
		t.Errorf("peek command = %q, want it to stay read-only", cmd)
	}
}

func TestImapFetchReadsThePlainTextPart(t *testing.T) {
	c, _ := fakeIMAP(multipartFixture())
	from, subject, body, attachments, err := imapFetch(c, 7)
	if err != nil {
		t.Fatalf("imapFetch: %v", err)
	}
	if from != "sender@example.com" {
		t.Errorf("from = %q", from)
	}
	if subject != "Quarterly report" {
		t.Errorf("subject = %q", subject)
	}
	if body != "plain body" {
		t.Errorf("body = %q, want the text/plain part", body)
	}
	if len(attachments) != 0 {
		t.Errorf("attachments = %#v, want none", attachments)
	}
}

func TestImapFetchPeekReadsThePlainTextPart(t *testing.T) {
	c, _ := fakeIMAP(multipartFixture())
	_, _, _, body, err := imapFetchPeek(c, 7)
	if err != nil {
		t.Fatalf("imapFetchPeek: %v", err)
	}
	if body != "plain body" {
		t.Errorf("body = %q, want the text/plain part", body)
	}
}

func TestImapFetchFallsBackToTheMarkupPart(t *testing.T) {
	header := []string{
		"From: sender@example.com",
		"Subject: Markup only",
		`Content-Type: multipart/alternative; boundary="b1"`,
		"",
	}
	body := []string{
		"--b1",
		"Content-Type: text/html; charset=utf-8",
		"",
		"<p>markup body</p>",
		"--b1--",
	}
	c, _ := fakeIMAP(header, body)
	_, _, got, _, err := imapFetch(c, 7)
	if err != nil {
		t.Fatalf("imapFetch: %v", err)
	}
	if got != "markup body" {
		t.Errorf("body = %q, want the markup read as text", got)
	}
}

func TestImapFetchReportsAnAttachmentWithoutItsContent(t *testing.T) {
	header := []string{
		"From: sender@example.com",
		"Subject: Invoice",
		`Content-Type: multipart/mixed; boundary="b1"`,
		"",
	}
	body := []string{
		"--b1",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"see the invoice",
		"--b1",
		"Content-Type: application/pdf",
		"Content-Transfer-Encoding: base64",
		`Content-Disposition: attachment; filename="invoice.pdf"`,
		"",
		"JVBERi0xLjQK",
		"--b1--",
	}
	c, _ := fakeIMAP(header, body)
	_, _, got, attachments, err := imapFetch(c, 7)
	if err != nil {
		t.Fatalf("imapFetch: %v", err)
	}
	if got != "see the invoice" {
		t.Errorf("body = %q, want the text part", got)
	}
	if len(attachments) != 1 {
		t.Fatalf("attachments = %#v, want one", attachments)
	}
	a := attachments[0]
	if a.Filename != "invoice.pdf" || a.MediaType != "application/pdf" || a.Bytes != 9 {
		t.Errorf("attachment = %#v, want invoice.pdf application/pdf 9 bytes", a)
	}
}

// The body a remote party sends is bounded. The walk has its own budget, but
// the fallback body does not pass through it, so the bound belongs on the one
// function both IMAP paths use.
func TestImapFetchBoundsTheBody(t *testing.T) {
	header := []string{
		"From: sender@example.com",
		"Subject: Long note",
		"",
	}
	body := []string{strings.Repeat("a", MaxBodyBytes+100)}
	c, _ := fakeIMAP(header, body)
	_, _, got, _, err := imapFetch(c, 7)
	if err != nil {
		t.Fatalf("imapFetch: %v", err)
	}
	if len(got) != MaxBodyBytes {
		t.Errorf("body length = %d, want %d", len(got), MaxBodyBytes)
	}
}

// A message that is not MIME must read as it did before the walk existed.
func TestImapFetchKeepsAPlainBody(t *testing.T) {
	header := []string{
		"From: sender@example.com",
		"Subject: Plain note",
		"",
	}
	body := []string{"line one", "line two"}
	c, _ := fakeIMAP(header, body)
	_, _, got, attachments, err := imapFetch(c, 7)
	if err != nil {
		t.Fatalf("imapFetch: %v", err)
	}
	if got != "line one\nline two" {
		t.Errorf("body = %q, want the flat body", got)
	}
	if attachments != nil {
		t.Errorf("attachments = %#v, want nil", attachments)
	}
}
