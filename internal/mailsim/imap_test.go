package mailsim

import (
	"context"
	"testing"

	"roboticus/internal/mail"
)

// startIMAP returns a running simulator and a mail.Service pointed at it. The
// service is the real client, so the test exercises the engine's own parser.
func startIMAP(t *testing.T, mb *Mailbox, allowed []string) (*IMAPServer, *mail.Service) {
	t.Helper()
	srv, err := ListenIMAP(mb, 0)
	if err != nil {
		t.Fatalf("ListenIMAP: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	return srv, mail.NewService(mail.Config{
		FromAddress: "assistant@example.com",
		IMAPHost:    "127.0.0.1",
		IMAPPort:    srv.Port(),
		// Plain, because the simulator holds no certificate. An ephemeral port
		// also keeps the listener away from 993, which "auto" would force into
		// implicit TLS.
		IMAPSecurity: mail.SecurityPlain,
		Username:     "assistant",
		Password:     "not-a-real-password",
		// mailruntime.ConfigFromCore sets DenyOnEmpty, so an empty allowlist
		// admits nobody. The CLI prints Mailbox.Senders() for the same reason.
		AllowedSenders: allowed,
	})
}

// The poll must deliver the message into the engine's own buffer, with the
// sender, the subject and the body intact.
func TestPollDeliversTheInboxMessage(t *testing.T) {
	mb := NewMailbox()
	mb.Inject("zack@example.com", "Board pack", "Please review the board pack.")
	_, svc := startIMAP(t, mb, []string{"zack@example.com"})

	report, err := svc.PollOnceWithOptions(context.Background(), mail.PollOptions{
		IMAPSearch: mail.IMAPSearchUnseen,
		MarkSeen:   true,
	})
	if err != nil {
		t.Fatalf("PollOnceWithOptions: %v", err)
	}
	if report.Searched != 1 || report.Delivered != 1 {
		t.Fatalf("report = %+v, want one message searched and delivered", report)
	}

	msg, err := svc.Recv(context.Background())
	if err != nil {
		t.Fatalf("Recv: %v", err)
	}
	if msg == nil {
		t.Fatal("Recv returned nothing although the poll reported a delivery")
	}
	if msg.From != "zack@example.com" || msg.Subject != "Board pack" {
		t.Fatalf("message = %+v, want the seeded sender and subject", msg)
	}
	if msg.Body != "Please review the board pack." {
		t.Fatalf("body = %q, want the seeded body", msg.Body)
	}
}

// A second poll must find nothing. The first poll stored the \Seen flag, and
// without that the engine would re-deliver the same message on every cycle.
func TestSecondPollFindsNothingAfterStoreSeen(t *testing.T) {
	mb := NewMailbox()
	mb.Inject("zack@example.com", "Board pack", "body")
	_, svc := startIMAP(t, mb, []string{"zack@example.com"})
	opts := mail.PollOptions{IMAPSearch: mail.IMAPSearchUnseen, MarkSeen: true}

	if _, err := svc.PollOnceWithOptions(context.Background(), opts); err != nil {
		t.Fatalf("first poll: %v", err)
	}
	report, err := svc.PollOnceWithOptions(context.Background(), opts)
	if err != nil {
		t.Fatalf("second poll: %v", err)
	}
	if report.Searched != 0 || report.Delivered != 0 {
		t.Fatalf("second report = %+v, want nothing: the first poll marked the message seen", report)
	}

	// SEARCH ALL must still find it. Seen means read, not removed.
	all, err := svc.PollOnceWithOptions(context.Background(), mail.PollOptions{IMAPSearch: mail.IMAPSearchAll})
	if err != nil {
		t.Fatalf("search all poll: %v", err)
	}
	if all.Searched != 1 {
		t.Fatalf("SEARCH ALL report = %+v, want the seen message", all)
	}
}

// The allowlist fails closed. A sender with no entry must be counted as
// dropped and named in the report, because a silently eaten inbound message is
// the failure this field exists to make visible.
func TestPollDropsASenderOutsideTheAllowlist(t *testing.T) {
	mb := NewMailbox()
	mb.Inject("stranger@example.com", "Hello", "body")
	_, svc := startIMAP(t, mb, []string{"zack@example.com"})

	report, err := svc.PollOnceWithOptions(context.Background(), mail.PollOptions{
		IMAPSearch: mail.IMAPSearchUnseen,
	})
	if err != nil {
		t.Fatalf("PollOnceWithOptions: %v", err)
	}
	if report.Delivered != 0 || report.SkippedSender != 1 {
		t.Fatalf("report = %+v, want the message dropped by the allowlist", report)
	}
	if len(report.DroppedSenders) != 1 || report.DroppedSenders[0] != "stranger@example.com" {
		t.Fatalf("DroppedSenders = %v, want the rejected address named", report.DroppedSenders)
	}
}

// A body of several lines must arrive whole. The fetch response is line based,
// so a multi-line body is where a block marker or a terminator goes wrong.
func TestMultiLineBodySurvivesTheFetch(t *testing.T) {
	mb := NewMailbox()
	mb.Inject("zack@example.com", "Agenda", "First line.\nSecond line.\n\nFourth line.")
	_, svc := startIMAP(t, mb, []string{"zack@example.com"})

	if _, err := svc.PollOnceWithOptions(context.Background(), mail.PollOptions{IMAPSearch: mail.IMAPSearchUnseen}); err != nil {
		t.Fatalf("PollOnceWithOptions: %v", err)
	}
	msg, err := svc.Recv(context.Background())
	if err != nil || msg == nil {
		t.Fatalf("Recv = %v, %v, want the delivered message", msg, err)
	}
	if msg.Body != "First line.\nSecond line.\n\nFourth line." {
		t.Fatalf("body = %q, want every line of the seeded body", msg.Body)
	}
}

// A poll with MarkSeen false must leave the mailbox as it found it: the
// mailsmoke check uses it to read a live inbox without side effects. A FETCH of
// BODY[...] without .PEEK sets \Seen on a real server (RFC 3501 6.4.5), so the
// poll must fetch with BODY.PEEK and set \Seen only by its own STORE.
func TestPollWithoutMarkSeenLeavesTheMessageUnseen(t *testing.T) {
	mb := NewMailbox()
	mb.Inject("zack@example.com", "Board pack", "body")
	_, svc := startIMAP(t, mb, []string{"zack@example.com"})

	report, err := svc.PollOnceWithOptions(context.Background(), mail.PollOptions{IMAPSearch: mail.IMAPSearchUnseen})
	if err != nil || report.Delivered != 1 {
		t.Fatalf("poll = %+v, %v; want one delivery", report, err)
	}
	if got := mb.Search(true); len(got) != 1 {
		t.Fatalf("unseen after a MarkSeen=false poll = %v, want the message still unseen", got)
	}
}

// A message the allowlist drops must be marked \Seen when MarkSeen is on. The
// fetch uses BODY.PEEK and sets no flag, so without this STORE the same
// message would be fetched again on every UNSEEN poll.
func TestPollMarksASkippedSenderSeen(t *testing.T) {
	mb := NewMailbox()
	mb.Inject("stranger@example.com", "Hello", "body")
	_, svc := startIMAP(t, mb, []string{"zack@example.com"})

	report, err := svc.PollOnceWithOptions(context.Background(), mail.PollOptions{
		IMAPSearch: mail.IMAPSearchUnseen,
		MarkSeen:   true,
	})
	if err != nil || report.SkippedSender != 1 {
		t.Fatalf("poll = %+v, %v; want the sender skipped", report, err)
	}
	if got := mb.Search(true); len(got) != 0 {
		t.Fatalf("unseen after a MarkSeen=true poll = %v, want the skipped message seen", got)
	}
}
