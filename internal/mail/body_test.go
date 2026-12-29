package mail

import (
	"strings"
	"testing"
)

// alternativeFixture is the message a mail client sends: the same words twice,
// once as text and once as markup, wrapped in boundaries.
func alternativeFixture() string {
	return crlf(
		"From: zack@example.com",
		"Subject: Lunch",
		"Content-Type: multipart/alternative; boundary=\"b1\"",
		"",
		"--b1",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"Lunch at one.",
		"--b1",
		"Content-Type: text/html; charset=utf-8",
		"",
		"<html><body><p>Lunch at one.</p></body></html>",
		"--b1--",
		"",
	)
}

// TestParseRawMessageReadsThePlainTextPart pins the defect this ticket closes.
//
// Before the walk, the engine passed the whole MIME source to the agent: the
// boundary lines, the markup copy, and the encoded bytes. The reader had to
// find the words inside it. The body is now the part the sender wrote.
func TestParseRawMessageReadsThePlainTextPart(t *testing.T) {
	_, _, body, _ := parseRawMessage(alternativeFixture())

	if body != "Lunch at one." {
		t.Errorf("body = %q, want the text part", body)
	}
	if strings.Contains(body, "--b1") || strings.Contains(body, "<p>") {
		t.Errorf("the body still carries the MIME source:\n%s", body)
	}
}

// TestParseRawMessagePrefersTextOverMarkup pins the ORDER, not just the result.
//
// A message carrying both parts has two readable bodies. The text one is what
// the sender wrote; the markup one is a rendering of it. A test that read only
// the markup case would pass whichever part the code picked first.
func TestParseRawMessagePrefersTextOverMarkup(t *testing.T) {
	raw := crlf(
		"From: zack@example.com",
		"Content-Type: multipart/alternative; boundary=\"b1\"",
		"",
		"--b1",
		"Content-Type: text/html; charset=utf-8",
		"",
		"<p>the markup copy</p>",
		"--b1",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"the text copy",
		"--b1--",
		"",
	)

	// The markup part comes FIRST in the message. A reader that took the first
	// readable part would return it.
	if _, _, body, _ := parseRawMessage(raw); body != "the text copy" {
		t.Errorf("body = %q, want the text part although the markup part came first", body)
	}
}

// TestParseRawMessageFallsBackToTheMarkupPart pins the second choice. A sender
// that writes markup only still has words, and the reader must get them.
func TestParseRawMessageFallsBackToTheMarkupPart(t *testing.T) {
	raw := crlf(
		"From: zack@example.com",
		"Content-Type: multipart/mixed; boundary=\"b1\"",
		"",
		"--b1",
		"Content-Type: text/html; charset=utf-8",
		"",
		"<html><body><p>Room 2 is booked.</p><p>Ask Dana.</p></body></html>",
		"--b1--",
		"",
	)

	_, _, body, _ := parseRawMessage(raw)
	if !strings.Contains(body, "Room 2 is booked.") || !strings.Contains(body, "Ask Dana.") {
		t.Errorf("body = %q, want the words of both paragraphs", body)
	}
	if strings.Contains(body, "<") {
		t.Errorf("the body still carries tags: %q", body)
	}
}

// TestParseRawMessageKeepsTheFlatBodyWhenTheWalkReadsNothing pins the fallback.
//
// A message that declares a boundary the body never uses yields no parts. The
// engine must still show the operator what arrived, so the flat body stands.
func TestParseRawMessageKeepsTheFlatBodyWhenTheWalkReadsNothing(t *testing.T) {
	raw := crlf(
		"From: zack@example.com",
		"Content-Type: multipart/mixed; boundary=\"b1\"",
		"",
		"this message never writes the boundary",
		"",
	)

	_, _, body, attachments := parseRawMessage(raw)
	if !strings.Contains(body, "never writes the boundary") {
		t.Errorf("body = %q, want the flat body", body)
	}
	if len(attachments) != 0 {
		t.Errorf("attachments = %#v, want none", attachments)
	}
}

// TestParseRawMessageReportsAnAttachmentWithoutItsContent pins the second half
// of the ticket.
//
// The reader needs to know a file arrived and what it is. The bytes are the
// remote party's, nothing downstream reads them, and carrying them would put an
// arbitrary payload in every message record.
func TestParseRawMessageReportsAnAttachmentWithoutItsContent(t *testing.T) {
	raw := crlf(
		"From: zack@example.com",
		"Content-Type: multipart/mixed; boundary=\"b1\"",
		"",
		"--b1",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"The invoice is attached.",
		"--b1",
		"Content-Type: application/pdf; name=\"invoice.pdf\"",
		"Content-Disposition: attachment; filename=\"invoice.pdf\"",
		"Content-Transfer-Encoding: base64",
		"",
		"JVBERi0xLjQK",
		"--b1--",
		"",
	)

	_, _, body, attachments := parseRawMessage(raw)
	if body != "The invoice is attached." {
		t.Errorf("body = %q, want the text part alone", body)
	}
	if len(attachments) != 1 {
		t.Fatalf("attachments = %#v, want one", attachments)
	}
	got := attachments[0]
	if got.Filename != "invoice.pdf" || got.MediaType != "application/pdf" {
		t.Errorf("attachment = %#v, want the pdf named by the message", got)
	}
	// "JVBERi0xLjQK" decodes to the nine bytes "%PDF-1.4\n". The size is of the
	// DECODED file, which is what an operator reads as a file size.
	if got.Bytes != 9 {
		t.Errorf("attachment bytes = %d, want 9 decoded bytes", got.Bytes)
	}
	if strings.Contains(body, "%PDF") || strings.Contains(body, "JVBER") {
		t.Errorf("the attachment content reached the body: %q", body)
	}
}

// TestReadableBodyTreatsANamedTextPartAsAFile pins the rule that a name wins.
//
// A sender who attaches notes.txt means it as a file. Taken as the body, it
// would replace the message the sender wrote.
func TestReadableBodyTreatsANamedTextPartAsAFile(t *testing.T) {
	parts := []Part{
		{MediaType: "text/plain", Content: "read the notes"},
		{MediaType: "text/plain", Filename: "notes.txt", Content: "the notes themselves"},
	}

	body, attachments := readableBody(parts, "fallback")
	if body != "read the notes" {
		t.Errorf("body = %q, want the unnamed part", body)
	}
	if len(attachments) != 1 || attachments[0].Filename != "notes.txt" {
		t.Errorf("attachments = %#v, want notes.txt", attachments)
	}
}

// TestReadableBodyTreatsAnUnnamedNonTextPartAsAFile pins the second half of the
// rule.
//
// Most senders name an attachment, so a test that used only named parts would
// pass with the name check alone. A part with no name and a media type no
// reader can use is still a file, and the record must say it arrived.
func TestReadableBodyTreatsAnUnnamedNonTextPartAsAFile(t *testing.T) {
	parts := []Part{
		{MediaType: "text/plain", Content: "see below"},
		{MediaType: "application/octet-stream", Content: "0123456789"},
	}

	body, attachments := readableBody(parts, "fallback")
	if body != "see below" {
		t.Errorf("body = %q, want the text part", body)
	}
	if len(attachments) != 1 {
		t.Fatalf("attachments = %#v, want the unnamed part reported", attachments)
	}
	if attachments[0].Filename != "" || attachments[0].MediaType != "application/octet-stream" {
		t.Errorf("attachment = %#v, want an unnamed octet-stream", attachments[0])
	}
}

// TestReadableBodyKeepsTheFirstPartOfEachKind pins first-wins.
//
// A reply or a forward carries the sender's own words first and the quoted
// message after it. Last-wins would hand the reader the quoted copy and drop
// what the sender actually wrote.
func TestReadableBodyKeepsTheFirstPartOfEachKind(t *testing.T) {
	plainFirst := []Part{
		{MediaType: "text/plain", Content: "what the sender wrote"},
		{MediaType: "text/plain", Content: "the quoted message"},
	}
	if body, _ := readableBody(plainFirst, "fallback"); body != "what the sender wrote" {
		t.Errorf("body = %q, want the first text part", body)
	}

	markupOnly := []Part{
		{MediaType: "text/html", Content: "<p>what the sender wrote</p>"},
		{MediaType: "text/html", Content: "<p>the quoted message</p>"},
	}
	if body, _ := readableBody(markupOnly, "fallback"); body != "what the sender wrote" {
		t.Errorf("body = %q, want the first markup part", body)
	}
}

// TestReadableBodyFallsBackWhenTheOnlyPartIsAFile pins that a message of one
// attachment and no text still shows the operator what arrived.
func TestReadableBodyFallsBackWhenTheOnlyPartIsAFile(t *testing.T) {
	parts := []Part{{MediaType: "application/pdf", Filename: "invoice.pdf", Content: "%PDF"}}

	if body, _ := readableBody(parts, "the flat body"); body != "the flat body" {
		t.Errorf("body = %q, want the fallback", body)
	}
}

// TestReadableBodySkipsAnEmptyTextPart pins that an empty part is not an answer.
//
// A client that sends an empty text/plain beside a full text/html would leave
// the reader with nothing, and the words are in the message.
func TestReadableBodySkipsAnEmptyTextPart(t *testing.T) {
	parts := []Part{
		{MediaType: "text/plain", Content: "   \r\n"},
		{MediaType: "text/html", Content: "<p>the words</p>"},
	}

	if body, _ := readableBody(parts, "fallback"); body != "the words" {
		t.Errorf("body = %q, want the markup part", body)
	}
}

// TestStripMarkupDropsScriptAndStyleContent pins why those blocks go first.
//
// Their content is not markup and not text. A tag strip alone would leave the
// reader a page of CSS and JavaScript with the message buried in it.
func TestStripMarkupDropsScriptAndStyleContent(t *testing.T) {
	body := stripMarkup(`<html><head><style>p { color: red; }</style>` +
		`<script>var x = 1;</script></head><body><p>Hello</p></body></html>`)

	if body != "Hello" {
		t.Errorf("stripMarkup = %q, want the text alone", body)
	}
}

// TestStripMarkupKeepsTheLineBreaks pins that structure survives.
//
// A list or a set of paragraphs read as one run-on line loses the separation
// the sender wrote, which is the part a reader uses to tell items apart.
func TestStripMarkupKeepsTheLineBreaks(t *testing.T) {
	body := stripMarkup("<ul><li>first</li><li>second</li></ul>")

	if body != "first\nsecond" {
		t.Errorf("stripMarkup = %q, want one item on each line", body)
	}
}

// TestStripMarkupUnescapesEntities pins that the reader gets the character and
// not its spelling. A subject written as "R&amp;D" is about R&D.
func TestStripMarkupUnescapesEntities(t *testing.T) {
	if body := stripMarkup("<p>R&amp;D &lt;budget&gt;</p>"); body != "R&D <budget>" {
		t.Errorf("stripMarkup = %q, want the unescaped text", body)
	}
}

// TestAttachmentMetadataIsAbsentWhenNothingIsAttached pins the absent key.
//
// An empty list and a missing key read differently: the first says the message
// carried no file, the second says nothing was looked for.
func TestAttachmentMetadataIsAbsentWhenNothingIsAttached(t *testing.T) {
	if list := attachmentMetadata(nil); list != nil {
		t.Errorf("attachmentMetadata(nil) = %#v, want nil", list)
	}
}

// TestAttachmentMetadataCarriesEachField pins the recorded shape. A reader
// learns these keys once and reads every protocol with them.
func TestAttachmentMetadataCarriesEachField(t *testing.T) {
	list := attachmentMetadata([]Attachment{{Filename: "invoice.pdf", MediaType: "application/pdf", Bytes: 9}})

	if len(list) != 1 {
		t.Fatalf("attachmentMetadata = %#v, want one entry", list)
	}
	for key, want := range map[string]any{"filename": "invoice.pdf", "media_type": "application/pdf", "bytes": 9} {
		if got := list[0][key]; got != want {
			t.Errorf("%s = %#v, want %#v", key, got, want)
		}
	}
}
