package mail

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// A reply joins the thread only if its References carry the chain the other
// party sent plus the message it answers. A client that sees only In-Reply-To
// can lose the thread once a message in the middle is gone.
func TestReplyReferencesCarryTheChainAndTheAnsweredID(t *testing.T) {
	prev := MessageRecord{MessageID: "<c@x>", References: []string{"<a@x>", "<b@x>"}}
	inReplyTo, refs := replyThreading(prev)
	if inReplyTo != "<c@x>" {
		t.Errorf("In-Reply-To = %q, want the answered message", inReplyTo)
	}
	if want := []string{"<a@x>", "<b@x>", "<c@x>"}; !reflect.DeepEqual(refs, want) {
		t.Errorf("References = %v, want %v", refs, want)
	}
}

// A long thread must not grow the header without bound. The root stays,
// because clients group a thread by its first id, and the newest ids stay,
// because they are the parents a client looks for.
func TestReplyReferencesKeepTheRootAndTheNewestWhenCapped(t *testing.T) {
	var chain []string
	for i := 0; i < MaxReferences+5; i++ {
		chain = append(chain, fmt.Sprintf("<m%d@x>", i))
	}
	prev := MessageRecord{MessageID: "<last@x>", References: chain}
	_, refs := replyThreading(prev)
	if len(refs) != MaxReferences {
		t.Fatalf("len(References) = %d, want the cap %d", len(refs), MaxReferences)
	}
	if refs[0] != "<m0@x>" {
		t.Errorf("References[0] = %q, want the thread root", refs[0])
	}
	if refs[len(refs)-1] != "<last@x>" {
		t.Errorf("last reference = %q, want the answered message", refs[len(refs)-1])
	}
}

// References is often folded over several lines. A reader that does not unfold
// it keeps only the first line and loses the rest of the chain.
func TestThreadHeadersReadAFoldedReferencesField(t *testing.T) {
	header := "From: a@x\r\nMessage-ID: <c@x>\r\nIn-Reply-To: <b@x>\r\nReferences: <a@x>\r\n\t<b@x>\r\n"
	got := threadHeadersOf(header)
	want := threadHeaders{MessageID: "<c@x>", InReplyTo: "<b@x>", References: []string{"<a@x>", "<b@x>"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("threadHeadersOf = %+v, want %+v", got, want)
	}
}

func TestThreadIDIsTheRootOfTheChain(t *testing.T) {
	cases := []struct {
		name string
		h    threadHeaders
		want string
	}{
		{"references", threadHeaders{MessageID: "<c@x>", InReplyTo: "<b@x>", References: []string{"<a@x>", "<b@x>"}}, "<a@x>"},
		{"in-reply-to only", threadHeaders{MessageID: "<c@x>", InReplyTo: "<b@x>"}, "<b@x>"},
		{"new thread", threadHeaders{MessageID: "<c@x>"}, "<c@x>"},
	}
	for _, tc := range cases {
		if got := tc.h.threadID(); got != tc.want {
			t.Errorf("%s: threadID = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func threadedHeader() []string {
	return []string{
		"From: Sender <Sender@Example.com>",
		"Subject: Re: Budget",
		"Message-ID: <in-2@example.com>",
		"In-Reply-To: <out-1@example.com>",
		"References: <root@example.com> <out-1@example.com>",
		"Content-Type: text/plain",
		"",
	}
}

func assertInboundRecorded(t *testing.T, store ThreadStore) {
	t.Helper()
	rec, ok, err := store.LatestWith(context.Background(), "sender@example.com")
	if err != nil || !ok {
		t.Fatalf("LatestWith = %+v, %v, %v; want the inbound message recorded under the normalized sender", rec, ok, err)
	}
	want := MessageRecord{
		MessageID:     "<in-2@example.com>",
		ThreadID:      "<root@example.com>",
		Direction:     DirectionInbound,
		Correspondent: "sender@example.com",
		InReplyTo:     "<out-1@example.com>",
		References:    []string{"<root@example.com>", "<out-1@example.com>"},
		Subject:       "Re: Budget",
	}
	if !reflect.DeepEqual(rec, want) {
		t.Errorf("record = %+v\nwant     %+v", rec, want)
	}
}

func TestIMAPSessionRecordsTheInboundMessageForThreading(t *testing.T) {
	s := allowAll()
	store := NewMemoryThreadStore()
	s.SetThreadStore(store)
	if _, err := s.imapSession(context.Background(), imapSessionReplay(threadedHeader(), []string{"ok"}), PollOptions{}); err != nil {
		t.Fatalf("imapSession: %v", err)
	}
	if got := pushedOne(t, s).Metadata["message_id"]; got != "<in-2@example.com>" {
		t.Errorf("metadata message_id = %#v, want the Message-ID header", got)
	}
	assertInboundRecorded(t, store)
}

func TestPOP3SessionRecordsTheInboundMessageForThreading(t *testing.T) {
	s := allowAll()
	store := NewMemoryThreadStore()
	s.SetThreadStore(store)
	if err := s.pop3Session(context.Background(), pop3SessionReplay(append(threadedHeader(), "ok"))); err != nil {
		t.Fatalf("pop3Session: %v", err)
	}
	if got := pushedOne(t, s).Metadata["message_id"]; got != "<in-2@example.com>" {
		t.Errorf("metadata message_id = %#v, want the Message-ID header", got)
	}
	assertInboundRecorded(t, store)
}

// A sender the allowlist drops must leave no thread state. Otherwise a stranger
// could choose the In-Reply-To of the next message the engine sends them.
func TestADroppedSenderLeavesNoThreadRecord(t *testing.T) {
	s := NewService(Config{AllowedSenders: []string{"someone-else@example.com"}})
	store := NewMemoryThreadStore()
	s.SetThreadStore(store)
	if _, err := s.imapSession(context.Background(), imapSessionReplay(threadedHeader(), []string{"ok"}), PollOptions{}); err != nil {
		t.Fatalf("imapSession: %v", err)
	}
	if rec, ok, _ := store.LatestWith(context.Background(), "sender@example.com"); ok {
		t.Errorf("a dropped sender was recorded: %+v", rec)
	}
}

// The poll fetch must carry the thread headers into the fetched message.
// Without them every inbound message starts a new thread.
func TestImapFetchReadsTheThreadHeaders(t *testing.T) {
	c, _ := fakeIMAPWhole(threadedHeader(), []string{"ok"})
	m, err := imapFetch(c, 7)
	if err != nil {
		t.Fatalf("imapFetch: %v", err)
	}
	want := threadHeaders{
		MessageID:  "<in-2@example.com>",
		InReplyTo:  "<out-1@example.com>",
		References: []string{"<root@example.com>", "<out-1@example.com>"},
	}
	if !reflect.DeepEqual(m.Thread, want) {
		t.Errorf("Thread = %+v, want %+v", m.Thread, want)
	}
}

// Message-IDs come from mail a stranger can write, and a reply copies them into
// its own headers. An id with a space, a control byte or no '@' is not an RFC
// 5322 msg-id, and an id that carries CR or LF could add a header (a Bcc) to
// the reply. The parser drops every such id instead of copying it.
func TestMessageIDsDropMalformedIDs(t *testing.T) {
	long := "<" + strings.Repeat("a", MaxMessageIDBytes) + "@x>"
	value := "<ok@x> <a b@x> <ctl\x00@x> <nodomain> <cr\r\nBcc: e@vil> " + long + " <@x> <a@> <two@@x> <last@x>"
	got := messageIDs(value)
	want := []string{"<ok@x>", "<last@x>"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("messageIDs = %q, want only the valid ids %q", got, want)
	}
}

// A stored record may predate a stricter parser. Reply headers are built from
// it, so the reply path checks each id again and drops the bad ones.
func TestReplyThreadingDropsStoredIDsThatAreNotValid(t *testing.T) {
	prev := MessageRecord{MessageID: "<c@x>", References: []string{"<a@x>", "<bad\r\nBcc: e@vil>"}}
	inReplyTo, refs := replyThreading(prev)
	if inReplyTo != "<c@x>" || !reflect.DeepEqual(refs, []string{"<a@x>", "<c@x>"}) {
		t.Fatalf("replyThreading = %q, %q; want the bad reference dropped", inReplyTo, refs)
	}
	if inReplyTo, refs := replyThreading(MessageRecord{MessageID: "<bad\n@x>"}); inReplyTo != "" || refs != nil {
		t.Fatalf("replyThreading of a bad parent = %q, %q; want no threading", inReplyTo, refs)
	}
}

// RFC 5322 limits a header line to 998 bytes. MaxReferences ids of the longest
// valid size do not fit on one line, so the field is folded between ids.
func TestReferencesFieldFoldsUnderTheLineLimit(t *testing.T) {
	refs := make([]string, MaxReferences)
	for i := range refs {
		refs[i] = fmt.Sprintf("<%0*d@x>", MaxMessageIDBytes-4, i)
	}
	field := referencesField(refs)
	if !strings.HasPrefix(field, "References: ") || !strings.HasSuffix(field, "\r\n") {
		t.Fatalf("field = %q, want one References header", field)
	}
	for _, line := range strings.Split(strings.TrimSuffix(field, "\r\n"), "\r\n") {
		if len(line) > 998 {
			t.Fatalf("line of %d bytes, want at most 998", len(line))
		}
	}
	if got := threadHeadersOf(field).References; !reflect.DeepEqual(got, refs) {
		t.Fatalf("unfolded references = %d ids, want all %d back", len(got), len(refs))
	}
}
