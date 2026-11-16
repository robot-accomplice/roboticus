package mail

import (
	"bufio"
	"strconv"
	"strings"
	"testing"
)

func fakeIMAPRaw(response string) *imapConn {
	return &imapConn{scanner: bufio.NewScanner(strings.NewReader(response))}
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

func itoa(n int) string { return strconv.Itoa(n) }
