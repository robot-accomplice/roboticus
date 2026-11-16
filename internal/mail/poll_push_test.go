package mail

import (
	"bufio"
	"context"
	"io"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// These tests reach the push site of each poll loop with no network (KOP-368).
// The session step takes an open connection, so a canned server replay stands
// in for the socket. The rule they hold: an absent attachments key means "no
// files", and an empty list would say something else to a reader.

// imapSessionReplay is one poll session: SELECT, SEARCH that finds message 4,
// the FETCH of message 4, and LOGOUT. MarkSeen is off in these tests, so no
// STORE answer is needed.
func imapSessionReplay(header, body []string) *imapConn {
	lines := []string{"* 1 EXISTS", "A001 OK [READ-WRITE] selected", "* SEARCH 4", "A002 OK search completed"}
	// The poll fetch is FETCH n (BODY[]) and counts the bytes of the {n} literal,
	// so the size must be exact.
	msg := append(append([]string{}, header...), body...)
	size := 0
	for _, line := range msg {
		size += len(line) + 2
	}
	lines = append(lines, "* 4 FETCH (BODY[] {"+strconv.Itoa(size)+"}")
	lines = append(lines, msg...)
	lines = append(lines, ")", "A003 OK fetch completed", "A004 OK logout completed")
	return &imapConn{conn: fakeIMAPCloser{}, scanner: &fakeIMAPScanner{lines: lines}, writer: &fakeIMAPWriter{}}
}

// pop3SessionReplay is one poll session: LIST with one message, RETR of it,
// and QUIT. The raw message lines are dot-terminated as a POP3 server sends them.
func pop3SessionReplay(raw []string) *pop3Conn {
	lines := []string{"+OK 1 messages", "1 120", ".", "+OK message follows"}
	lines = append(lines, raw...)
	lines = append(lines, ".", "+OK bye")
	return &pop3Conn{
		conn:    fakeIMAPCloser{},
		scanner: bufio.NewScanner(strings.NewReader(strings.Join(lines, "\r\n") + "\r\n")),
		writer:  bufio.NewWriter(io.Discard),
	}
}

// attachmentFixture is a message with a text part and one PDF file. The file
// is base64 "hello", so the decoded byte count (5) differs from the encoded one.
func attachmentFixture() (header, body []string) {
	header = []string{
		"From: sender@example.com",
		"Subject: Contract",
		`Content-Type: multipart/mixed; boundary="m1"`,
		"",
	}
	body = []string{
		"--m1",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"see attached",
		"--m1",
		`Content-Type: application/pdf; name="contract.pdf"`,
		`Content-Disposition: attachment; filename="contract.pdf"`,
		"Content-Transfer-Encoding: base64",
		"",
		"aGVsbG8=",
		"--m1--",
	}
	return header, body
}

func plainFixture() (header, body []string) {
	return []string{"From: sender@example.com", "Subject: Hello", "Content-Type: text/plain", ""},
		[]string{"no files here"}
}

func pushedOne(t *testing.T, s *Service) *InboundMessage {
	t.Helper()
	msg, err := s.Recv(context.Background())
	if err != nil || msg == nil {
		t.Fatalf("Recv = %v, %v; want one pushed message", msg, err)
	}
	return msg
}

func allowAll() *Service {
	return NewService(Config{AllowedSenders: []string{"sender@example.com"}})
}

var wantContractFile = []map[string]any{{"filename": "contract.pdf", "media_type": "application/pdf", "bytes": 5}}

func TestIMAPSessionRecordsNoAttachmentsKeyForAMessageWithNoFiles(t *testing.T) {
	s := allowAll()
	if _, err := s.imapSession(context.Background(), imapSessionReplay(plainFixture()), PollOptions{}); err != nil {
		t.Fatalf("imapSession: %v", err)
	}
	msg := pushedOne(t, s)
	if _, ok := msg.Metadata["attachments"]; ok {
		t.Errorf("metadata has an attachments key %#v; a message with no files must have none", msg.Metadata["attachments"])
	}
}

func TestIMAPSessionRecordsTheFileNameTypeAndDecodedSize(t *testing.T) {
	s := allowAll()
	if _, err := s.imapSession(context.Background(), imapSessionReplay(attachmentFixture()), PollOptions{}); err != nil {
		t.Fatalf("imapSession: %v", err)
	}
	msg := pushedOne(t, s)
	if got := msg.Metadata["attachments"]; !reflect.DeepEqual(got, wantContractFile) {
		t.Errorf("attachments = %#v, want %#v", got, wantContractFile)
	}
	if msg.Body != "see attached" {
		t.Errorf("body = %q, want the text part", msg.Body)
	}
}

func TestPOP3SessionRecordsNoAttachmentsKeyForAMessageWithNoFiles(t *testing.T) {
	s := allowAll()
	header, body := plainFixture()
	if err := s.pop3Session(context.Background(), pop3SessionReplay(append(header, body...))); err != nil {
		t.Fatalf("pop3Session: %v", err)
	}
	msg := pushedOne(t, s)
	if _, ok := msg.Metadata["attachments"]; ok {
		t.Errorf("metadata has an attachments key %#v; a message with no files must have none", msg.Metadata["attachments"])
	}
}

func TestPOP3SessionRecordsTheFileNameTypeAndDecodedSize(t *testing.T) {
	s := allowAll()
	header, body := attachmentFixture()
	if err := s.pop3Session(context.Background(), pop3SessionReplay(append(header, body...))); err != nil {
		t.Fatalf("pop3Session: %v", err)
	}
	msg := pushedOne(t, s)
	if got := msg.Metadata["attachments"]; !reflect.DeepEqual(got, wantContractFile) {
		t.Errorf("attachments = %#v, want %#v", got, wantContractFile)
	}
}
