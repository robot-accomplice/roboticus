package mail

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
)

// crlf writes a fixture with the line ending a mail transport uses. A fixture
// written with bare newlines would prove the parser works on text no transport
// sends.
func crlf(lines ...string) string {
	return strings.Join(lines, "\r\n")
}

func mediaTypes(parts []Part) []string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, p.MediaType)
	}
	return out
}

func contentOf(t *testing.T, parts []Part, mediaType string) string {
	t.Helper()
	p, ok := FindPart(parts, mediaType)
	if !ok {
		t.Fatalf("no %s part, got %v", mediaType, mediaTypes(parts))
	}
	return strings.TrimSpace(p.Content)
}

// TestPartsReadsBothBodiesOfAnAlternative pins the common case: a mail client
// sends the same message twice, as text and as HTML. The agent needs the text
// one, and today it sees the boundaries instead.
func TestPartsReadsBothBodiesOfAnAlternative(t *testing.T) {
	raw := crlf(
		"From: zack@example.com",
		"Content-Type: multipart/alternative; boundary=\"b1\"",
		"",
		"--b1",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"the plain body",
		"--b1",
		"Content-Type: text/html; charset=utf-8",
		"",
		"<p>the html body</p>",
		"--b1--",
		"",
	)

	parts, err := Parts(raw)
	if err != nil {
		t.Fatalf("walking the message: %v", err)
	}
	if len(parts) != 2 {
		t.Fatalf("got %d parts %v, want 2", len(parts), mediaTypes(parts))
	}
	if got := contentOf(t, parts, "text/plain"); got != "the plain body" {
		t.Errorf("the plain part reads %q", got)
	}
	if got := contentOf(t, parts, "text/html"); got != "<p>the html body</p>" {
		t.Errorf("the html part reads %q", got)
	}
}

// TestPartsReportsLeavesNotContainers pins that a nested message yields the
// bodies, not the multipart/alternative that holds them.
//
// A caller that received the container would have to walk it again, which is
// the work this function exists to do once.
func TestPartsReportsLeavesNotContainers(t *testing.T) {
	raw := crlf(
		"Content-Type: multipart/mixed; boundary=\"outer\"",
		"",
		"--outer",
		"Content-Type: multipart/alternative; boundary=\"inner\"",
		"",
		"--inner",
		"Content-Type: text/plain",
		"",
		"the plain body",
		"--inner",
		"Content-Type: text/html",
		"",
		"<p>html</p>",
		"--inner--",
		"--outer",
		"Content-Type: text/calendar; method=REQUEST; charset=utf-8",
		"Content-Disposition: attachment; filename=\"invite.ics\"",
		"",
		"BEGIN:VCALENDAR",
		"--outer--",
		"",
	)

	parts, err := Parts(raw)
	if err != nil {
		t.Fatalf("walking the message: %v", err)
	}
	want := []string{"text/plain", "text/html", "text/calendar"}
	if got := mediaTypes(parts); len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i, p := range parts {
		if p.MediaType != want[i] {
			t.Errorf("part %d is %s, want %s", i, p.MediaType, want[i])
		}
		if strings.HasPrefix(p.MediaType, "multipart/") {
			t.Errorf("part %d is a container", i)
		}
	}
}

// TestFindPartMatchesOnTheMediaTypeAlone is the acceptance case beside the
// refusal case below. A calendar invitation always carries parameters, so a
// comparison against the whole header value finds nothing.
func TestFindPartMatchesOnTheMediaTypeAlone(t *testing.T) {
	parts := []Part{
		{MediaType: "text/plain"},
		{MediaType: "text/calendar", Params: map[string]string{"method": "REQUEST", "charset": "utf-8"}, Content: "BEGIN:VCALENDAR"},
	}

	got, ok := FindPart(parts, "text/calendar")
	if !ok {
		t.Fatal("no text/calendar part found")
	}
	if got.Content != "BEGIN:VCALENDAR" {
		t.Errorf("found the wrong part: %q", got.Content)
	}
	if _, ok := FindPart(parts, "TEXT/CALENDAR"); !ok {
		t.Error("the wanted media type is matched case sensitively")
	}
	// FindPart is exported and takes a slice the caller may have built. A part
	// whose media type is not lowered must still match.
	if _, ok := FindPart([]Part{{MediaType: "Text/Calendar"}}, "text/calendar"); !ok {
		t.Error("the part media type is matched case sensitively")
	}
	if _, ok := FindPart(parts, "application/ics"); ok {
		t.Error("a media type that is not present was found")
	}
}

// TestFindPartReturnsTheFirstMatch pins which part a caller gets when a message
// holds two of a type. The first is the one the sender put first, and a caller
// that wanted a different rule can walk the slice itself.
func TestFindPartReturnsTheFirstMatch(t *testing.T) {
	parts := []Part{
		{MediaType: "text/plain", Content: "first"},
		{MediaType: "text/plain", Content: "second"},
	}
	got, ok := FindPart(parts, "text/plain")
	if !ok || got.Content != "first" {
		t.Errorf("got %q %v, want the first part", got.Content, ok)
	}
}

func TestPartsDecodesTheTransferEncodings(t *testing.T) {
	const plain = "fee is 10 EUR, naïve"
	raw := crlf(
		"Content-Type: multipart/mixed; boundary=\"b\"",
		"",
		"--b",
		"Content-Type: text/plain",
		"Content-Transfer-Encoding: base64",
		"",
		base64.StdEncoding.EncodeToString([]byte(plain)),
		"--b",
		"Content-Type: text/html",
		"Content-Transfer-Encoding: quoted-printable",
		"",
		"fee is 10 EUR, na=C3=AFve",
		"--b--",
		"",
	)

	parts, err := Parts(raw)
	if err != nil {
		t.Fatalf("walking the message: %v", err)
	}
	if got := contentOf(t, parts, "text/plain"); got != plain {
		t.Errorf("the base64 part reads %q, want %q", got, plain)
	}
	if got := contentOf(t, parts, "text/html"); got != plain {
		t.Errorf("the quoted-printable part reads %q, want %q", got, plain)
	}
}

// TestPartsPassesAnUnknownEncodingThrough pins that an encoding the engine does
// not know does not lose the message. The operator still sees what arrived.
func TestPartsPassesAnUnknownEncodingThrough(t *testing.T) {
	raw := crlf(
		"Content-Type: text/plain",
		"Content-Transfer-Encoding: x-uuencode",
		"",
		"the raw body",
		"",
	)

	parts, err := Parts(raw)
	if err != nil {
		t.Fatalf("walking the message: %v", err)
	}
	if len(parts) != 1 {
		t.Fatalf("got %d parts, want 1", len(parts))
	}
	if got := strings.TrimSpace(parts[0].Content); got != "the raw body" {
		t.Errorf("the part reads %q", got)
	}
}

// TestPartsWithoutAContentTypeYieldsTheWholeBody pins the plain message every
// deployment sends today. The walk must not change what those messages produce.
func TestPartsWithoutAContentTypeYieldsTheWholeBody(t *testing.T) {
	raw := crlf(
		"From: zack@example.com",
		"Subject: lunch",
		"",
		"12:30 works.",
		"",
	)

	parts, err := Parts(raw)
	if err != nil {
		t.Fatalf("walking the message: %v", err)
	}
	if len(parts) != 1 {
		t.Fatalf("got %d parts %v, want 1", len(parts), mediaTypes(parts))
	}
	if parts[0].MediaType != "text/plain" {
		t.Errorf("the part is %s, want text/plain", parts[0].MediaType)
	}
	if got := strings.TrimSpace(parts[0].Content); got != "12:30 works." {
		t.Errorf("the part reads %q", got)
	}
}

// TestPartsNamesAnAttachment pins both places a filename is written. A sender
// that used Content-Type name only must still name the file.
func TestPartsNamesAnAttachment(t *testing.T) {
	cases := []struct {
		name   string
		header string
	}{
		{"content disposition", "Content-Disposition: attachment; filename=\"report.pdf\""},
		{"content type name", "Content-Type: application/pdf; name=\"report.pdf\""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw := crlf(
				"Content-Type: multipart/mixed; boundary=\"b\"",
				"",
				"--b",
				c.header,
				"",
				"bytes",
				"--b--",
				"",
			)
			parts, err := Parts(raw)
			if err != nil {
				t.Fatalf("walking the message: %v", err)
			}
			if len(parts) != 1 {
				t.Fatalf("got %d parts, want 1", len(parts))
			}
			if parts[0].Filename != "report.pdf" {
				t.Errorf("the part names %q, want report.pdf", parts[0].Filename)
			}
		})
	}
}

// TestPartsStopsAtTheNestingCap pins the bound. A message that nests without
// limit must not walk without limit.
//
// The fixture nests one level past the cap, so the innermost body is dropped
// and the walk still returns the parts it read above it.
func TestPartsStopsAtTheNestingCap(t *testing.T) {
	parts, err := Parts(nestedFixture(MaxMIMEDepth + 1))
	if err != nil {
		t.Fatalf("walking the message: %v", err)
	}
	for _, p := range parts {
		if strings.Contains(p.Content, "the deep body") {
			t.Fatal("a body past the nesting cap was returned")
		}
	}

	// The same fixture inside the cap is read. Without this case the test above
	// passes against a walk that returns nothing at all.
	parts, err = Parts(nestedFixture(MaxMIMEDepth))
	if err != nil {
		t.Fatalf("walking the shallow message: %v", err)
	}
	if _, ok := FindPart(parts, "text/plain"); !ok {
		t.Fatalf("the walk drops a body inside the cap, got %v", mediaTypes(parts))
	}
}

// TestPartsCapsNestingAtASaneDepth bounds the cap with a literal.
//
// The test above builds its fixture from MaxMIMEDepth, so it passes whatever
// that constant says. A constant raised to 1000 would still pass it, and the
// bound would be gone. 40 is not the policy: it is the depth beyond which no
// real mail nests, so a walk that reaches it is walking an attack.
func TestPartsCapsNestingAtASaneDepth(t *testing.T) {
	parts, err := Parts(nestedFixture(40))
	if err != nil {
		t.Fatalf("walking the message: %v", err)
	}
	for _, p := range parts {
		if strings.Contains(p.Content, "the deep body") {
			t.Fatal("the walk reached a body 40 levels deep")
		}
	}
}

// TestPartsSpendsTheContentBudgetAcrossParts pins that the cap is a total.
//
// Each part here fits on its own. A walk that checked each part against the
// whole cap would keep all three, and one message would hold three times the
// cap in memory.
func TestPartsSpendsTheContentBudgetAcrossParts(t *testing.T) {
	half := strings.Repeat("x", MaxMIMEContentBytes/2)
	raw := crlf(
		"Content-Type: multipart/mixed; boundary=\"b\"",
		"",
		"--b",
		"Content-Type: text/plain",
		"",
		half,
		"--b",
		"Content-Type: text/html",
		"",
		half,
		"--b",
		"Content-Type: text/calendar",
		"",
		half,
		"--b--",
		"",
	)

	parts, err := Parts(raw)
	if err != nil {
		t.Fatalf("walking the message: %v", err)
	}
	total := 0
	for _, p := range parts {
		total += len(p.Content)
	}
	if total > MaxMIMEContentBytes {
		t.Errorf("the walk returned %d bytes, over the %d cap", total, MaxMIMEContentBytes)
	}
	if _, ok := FindPart(parts, "text/calendar"); ok {
		t.Error("the third part was kept after the budget was spent")
	}
	if _, ok := FindPart(parts, "text/plain"); !ok {
		t.Error("the first part was dropped although it fits")
	}
}

// nestedFixture builds a multipart/mixed nested to depth levels with one
// text/plain body at the bottom.
func nestedFixture(depth int) string {
	var b strings.Builder
	for i := 0; i < depth; i++ {
		if i == 0 {
			fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=\"b%d\"\r\n\r\n", i)
		}
		fmt.Fprintf(&b, "--b%d\r\n", i)
		if i == depth-1 {
			b.WriteString("Content-Type: text/plain\r\n\r\nthe deep body\r\n")
		} else {
			fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=\"b%d\"\r\n\r\n", i+1)
		}
	}
	for i := depth - 1; i >= 0; i-- {
		fmt.Fprintf(&b, "--b%d--\r\n", i)
	}
	return b.String()
}

// TestPartsDropsContentPastTheSizeCap pins the content bound.
//
// The first part fits and is kept. The second does not fit in what is left, and
// is dropped whole rather than truncated: a half body that reads as complete is
// worse than an absent one.
func TestPartsDropsContentPastTheSizeCap(t *testing.T) {
	raw := crlf(
		"Content-Type: multipart/mixed; boundary=\"b\"",
		"",
		"--b",
		"Content-Type: text/plain",
		"",
		"the small body",
		"--b",
		"Content-Type: text/html",
		"",
		strings.Repeat("x", MaxMIMEContentBytes+1),
		"--b--",
		"",
	)

	parts, err := Parts(raw)
	if err != nil {
		t.Fatalf("walking the message: %v", err)
	}
	if got := contentOf(t, parts, "text/plain"); got != "the small body" {
		t.Errorf("the small part reads %q", got)
	}
	if p, ok := FindPart(parts, "text/html"); ok {
		t.Errorf("a part past the size cap was returned, %d bytes", len(p.Content))
	}
}

// TestPartsSurvivesAMalformedBoundary pins that bad input returns what was read.
//
// The sender controls the bytes. A panic or an error that loses the whole
// message would let one malformed message stop the inbox.
func TestPartsSurvivesAMalformedBoundary(t *testing.T) {
	raw := crlf(
		"Content-Type: multipart/mixed; boundary=\"b\"",
		"",
		"--b",
		"Content-Type: text/plain",
		"",
		"the first body",
		"--b",
		"Content-Type: text/html",
		"",
		"<p>no closing boundary follows</p>",
	)

	parts, err := Parts(raw)
	if err != nil {
		t.Fatalf("walking the message: %v", err)
	}
	if got := contentOf(t, parts, "text/plain"); got != "the first body" {
		t.Errorf("the part read before the break is %q", got)
	}
}

// TestPartsKeepsTheFirstHeaderValue pins the same rule parseHeaderFields states.
//
// A message that carries Content-Type twice lets the sender choose which one a
// reader believes. The engine reads the first, as a relay does.
func TestPartsKeepsTheFirstHeaderValue(t *testing.T) {
	raw := crlf(
		"Content-Type: text/plain",
		"Content-Type: multipart/mixed; boundary=\"b\"",
		"",
		"--b",
		"Content-Type: text/html",
		"",
		"<p>the appended part</p>",
		"--b--",
		"",
	)

	parts, err := Parts(raw)
	if err != nil {
		t.Fatalf("walking the message: %v", err)
	}
	if len(parts) != 1 {
		t.Fatalf("got %d parts %v, want 1", len(parts), mediaTypes(parts))
	}
	if parts[0].MediaType != "text/plain" {
		t.Errorf("the walk read the second Content-Type: %s", parts[0].MediaType)
	}
}
