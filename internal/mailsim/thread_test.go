package mailsim

import (
	"context"
	netmail "net/mail"
	"strings"
	"testing"

	"roboticus/internal/mail"
)

// A reply must join the thread the other party started, and it must still do so
// after a restart. The test polls with one service, then sends with a new one
// that shares only the thread store: the state a restart keeps.
func TestReplyAfterRestartThreadsToTheInboundMessage(t *testing.T) {
	mb := NewMailbox()
	mb.Inject("zack@example.com", "Budget", "Please confirm the budget.")
	store := mail.NewMemoryThreadStore()

	_, poller := startIMAP(t, mb, []string{"zack@example.com"})
	poller.SetThreadStore(store)
	if _, err := poller.PollOnceWithOptions(context.Background(), mail.PollOptions{IMAPSearch: mail.IMAPSearchAll}); err != nil {
		t.Fatalf("poll: %v", err)
	}

	_, sender := startSMTP(t, mb)
	sender.SetThreadStore(store)
	for _, body := range []string{"Confirmed.", "One more note."} {
		if err := sender.Send(context.Background(), mail.OutboundMessage{
			To:       "zack@example.com",
			Body:     body,
			Metadata: map[string]any{"subject": "Re: Budget"},
		}); err != nil {
			t.Fatalf("Send: %v", err)
		}
	}

	sent := mb.Sent()
	if len(sent) != 2 {
		t.Fatalf("sent %d messages, want 2", len(sent))
	}
	inbound := "<sim-1@mailsim.local>"
	if got := headerValue(sent[0].Raw, "In-Reply-To"); got != inbound {
		t.Errorf("first reply In-Reply-To = %q, want the inbound message %s", got, inbound)
	}
	firstID := headerValue(sent[0].Raw, "Message-ID")
	if got := headerValue(sent[1].Raw, "In-Reply-To"); firstID == "" || got != firstID {
		t.Errorf("second reply In-Reply-To = %q, want the first reply %q", got, firstID)
	}
	if got, want := headerValue(sent[1].Raw, "References"), inbound+" "+firstID; got != want {
		t.Errorf("second reply References = %q, want %q: the thread root was lost", got, want)
	}
}

// headerValue reads a header the way a mail client does: folded lines are
// joined, so a folded References field reads as one space-separated value.
func headerValue(raw, name string) string {
	msg, err := netmail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		return ""
	}
	return msg.Header.Get(name)
}
