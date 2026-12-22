package mail

import (
	"bufio"
	"strconv"
	"strings"
	"testing"
)

func fakeIMAPRaw(response string) *imapConn {
	return &imapConn{reader: bufio.NewReader(strings.NewReader(response))}
}

func TestReadFetchRawKeepsTheWholeMessageWithCRLF(t *testing.T) {
	// The message holds a line that is exactly ")". A reader that stops at the first ")" line
	// would cut it there and verify a truncated body.
	msg := "From: a@example.com\r\nSubject: hi\r\n\r\nline\r\n)\r\nlast\r\n"
	resp := "* 1 FETCH (BODY[] {" + itoa(len(msg)) + "}\r\n" + msg + ")\r\nA001 OK FETCH completed\r\n"
	raw, err := readFetchRaw(fakeIMAPRaw(resp), "A001")
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != msg {
		t.Errorf("raw = %q, want %q", raw, msg)
	}
	from, subject, body, _ := parseRawMessage(strings.ReplaceAll(string(raw), "\r\n", "\n"))
	if from != "a@example.com" || subject != "hi" || body != "line\n)\nlast" {
		t.Errorf("parsed = %q %q %q", from, subject, body)
	}
}

func TestReadFetchRawFailsOnNoAndOnClosedConnection(t *testing.T) {
	if _, err := readFetchRaw(fakeIMAPRaw("A001 NO nope\r\n"), "A001"); err == nil {
		t.Error("want error on NO")
	}
	if _, err := readFetchRaw(fakeIMAPRaw("* 1 FETCH (BODY[] {3}\r\nab\r\n"), "A001"); err == nil {
		t.Error("want error when the connection closes before the tagged OK")
	}
}

func TestRawWireRestoresCRLF(t *testing.T) {
	if got := string(rawWire("A: 1\n\nbody\n")); got != "A: 1\r\n\r\nbody\r\n" {
		t.Errorf("got %q", got)
	}
}

// KOP-410 acceptance 1: a FETCH literal whose body contains bare LF lines must return
// the exact announced octet count and exact wire bytes without inserting synthetic CRs.
func TestReadFetchRaw_BareLFInLiteralPreservesExactOctets(t *testing.T) {
	msg := "From: a@example.com\nSubject: bare lf\n\nline one\nline two\nline three\n"
	resp := "* 1 FETCH (BODY[] {" + itoa(len(msg)) + "}\r\n" + msg + ")\r\nA001 OK FETCH completed\r\n"
	raw, err := readFetchRaw(fakeIMAPRaw(resp), "A001")
	if err != nil {
		t.Fatalf("readFetchRaw: %v", err)
	}
	if len(raw) != len(msg) {
		t.Fatalf("len(raw) = %d, want announced octet count %d", len(raw), len(msg))
	}
	if string(raw) != msg {
		t.Fatalf("raw bytes drifted from wire literal:\ngot:  %q\nwant: %q", string(raw), msg)
	}
}

// KOP-410 acceptance 2: a literal line starting with the fetch tag (even after bare LF lines)
// must be returned as message content, never acted on as a protocol response.
func TestReadFetchRaw_LiteralLineWithFetchTagStaysMessageContent(t *testing.T) {
	msg := "From: a@example.com\nSubject: tag inside body\n\nfirst line\nA001 OK spoofed protocol line\n* 1 FETCH (BODY[] {999}\ntrailing content\n"
	resp := "* 1 FETCH (BODY[] {" + itoa(len(msg)) + "}\r\n" + msg + ")\r\nA001 OK FETCH completed\r\n"
	raw, err := readFetchRaw(fakeIMAPRaw(resp), "A001")
	if err != nil {
		t.Fatalf("readFetchRaw: %v", err)
	}
	if string(raw) != msg {
		t.Fatalf("literal containing fetch tag was truncated or desynced:\ngot:  %q\nwant: %q", string(raw), msg)
	}
}

// KOP-410 acceptance 3: a mismatch between the announced octet count and available bytes
// fails closed with an error rather than returning a short message.
func TestReadFetchRaw_ShortLiteralFailsClosed(t *testing.T) {
	resp := "* 1 FETCH (BODY[] {50}\r\nonly ten..\r\n"
	raw, err := readFetchRaw(fakeIMAPRaw(resp), "A001")
	if err == nil {
		t.Fatalf("expected error on short literal, got raw=%q", string(raw))
	}
	if raw != nil {
		t.Fatalf("short literal must drop the message (nil), got %q", string(raw))
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
