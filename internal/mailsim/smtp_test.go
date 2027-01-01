package mailsim

import (
	"context"
	"errors"
	"strings"
	"testing"

	"roboticus/internal/mail"
)

// startSMTP returns a running simulator and a mail.Service pointed at it. The
// service is the real client, not a stand-in: a simulator that only satisfies a
// hand-written client proves nothing about the engine.
func startSMTP(t *testing.T, mb *Mailbox) (*SMTPServer, *mail.Service) {
	t.Helper()
	srv, err := ListenSMTP(mb, 0)
	if err != nil {
		t.Fatalf("ListenSMTP: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	return srv, mail.NewService(mail.Config{
		FromAddress: "assistant@example.com",
		SMTPHost:    "127.0.0.1",
		SMTPPort:    srv.Port(),
		// Plain, because the simulator holds no certificate. Port 0 also keeps the
		// bound port away from 993 and 995, which "auto" would force into implicit TLS.
		SMTPSecurity: mail.SecurityPlain,
	})
}

// The point of the simulator is that the engine's own send path runs unchanged.
// This asserts the recipient, the subject and the body survive the round trip.
func TestSendReachesTheMailbox(t *testing.T) {
	mb := NewMailbox()
	_, svc := startSMTP(t, mb)

	err := svc.Send(context.Background(), mail.OutboundMessage{
		To:       "zack@example.com",
		Body:     "The board pack is attached.",
		Metadata: map[string]any{"subject": "Board pack"},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	sent := mb.Sent()
	if len(sent) != 1 {
		t.Fatalf("Sent() = %+v, want exactly one message", sent)
	}
	got := sent[0]
	if got.To != "zack@example.com" || got.From != "assistant@example.com" {
		t.Fatalf("envelope = %s -> %s, want the configured sender and the message recipient", got.From, got.To)
	}
	if got.Subject != "Board pack" {
		t.Fatalf("subject = %q, want the subject from the message metadata", got.Subject)
	}
	if !strings.Contains(got.Body, "The board pack is attached.") {
		t.Fatalf("body = %q, want the message body", got.Body)
	}
	if !strings.Contains(got.Raw, "Message-ID:") {
		t.Fatalf("raw payload has no Message-ID header, so the thread headers were not captured")
	}
}

// A scripted failure must surface as the engine's own wrapped error. The engine
// wraps each SMTP step with a distinct prefix, so the prefix is what tells a
// caller which step failed. A test that only asserts "an error" cannot tell a
// refused recipient from a refused body.
func TestScriptedFailureSurfacesAtTheRightStep(t *testing.T) {
	cases := []struct {
		name       string
		failure    Failure
		wantPrefix string
		// wantNotAccepted is true only when the refusal came before any body
		// byte. That sentinel is what lets a caller retry without a duplicate.
		wantNotAccepted bool
	}{
		{
			name:            "a greylisted recipient is refused at RCPT TO",
			failure:         Failure{Recipient: "greylist@example.com", Code: 450, Step: StepRcpt},
			wantPrefix:      "rcpt to:",
			wantNotAccepted: true,
		},
		{
			name: "a recipient that refuses the content fails when the body is closed",
			// The server returns its verdict at the "." terminator, so the engine
			// sees the refusal from w.Close and not from client.Data.
			failure:    Failure{Recipient: "reject@example.com", Code: 550, Step: StepData},
			wantPrefix: "close body:",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mb := NewMailbox()
			if err := mb.AddFailure(tc.failure); err != nil {
				t.Fatalf("AddFailure: %v", err)
			}
			_, svc := startSMTP(t, mb)

			err := svc.Send(context.Background(), mail.OutboundMessage{
				To:   tc.failure.Recipient,
				Body: "body",
			})
			if err == nil {
				t.Fatal("Send reported success although the recipient is scripted to fail")
			}
			if !strings.Contains(err.Error(), tc.wantPrefix) {
				t.Fatalf("error = %v, want the %q step", err, tc.wantPrefix)
			}
			if got := errors.Is(err, mail.ErrSendNotAccepted); got != tc.wantNotAccepted {
				t.Fatalf("errors.Is(err, ErrSendNotAccepted) = %v, want %v: err = %v", got, tc.wantNotAccepted, err)
			}
			if got := mb.Sent(); len(got) != 0 {
				t.Fatalf("Sent() = %+v, want nothing recorded for a refused message", got)
			}
		})
	}
}

// A failure is scripted per recipient. A second recipient with no entry must
// still go through, or one scripted address would disable the whole simulator.
func TestUnscriptedRecipientStillSucceeds(t *testing.T) {
	mb := NewMailbox()
	if err := mb.AddFailure(Failure{Recipient: "reject@example.com", Code: 550, Step: StepRcpt}); err != nil {
		t.Fatalf("AddFailure: %v", err)
	}
	_, svc := startSMTP(t, mb)

	if err := svc.Send(context.Background(), mail.OutboundMessage{To: "ok@example.com", Body: "body"}); err != nil {
		t.Fatalf("Send to an address with no scripted failure: %v", err)
	}
	if got := mb.Sent(); len(got) != 1 || got[0].To != "ok@example.com" {
		t.Fatalf("Sent() = %+v, want the one accepted message", got)
	}
}

// A CR or LF in To or Subject would end the header and let the text add new
// headers, such as a Bcc to another address. Send must refuse it before it
// claims or dials, so nothing reaches the server.
func TestSendRefusesALineBreakInAHeader(t *testing.T) {
	cases := map[string]mail.OutboundMessage{
		"subject": {To: "ops@example.com", Body: "b", Metadata: map[string]any{"subject": "Hi\r\nBcc: spy@example.com"}},
		"to":      {To: "ops@example.com\nBcc: spy@example.com", Body: "b"},
	}
	for name, msg := range cases {
		t.Run(name, func(t *testing.T) {
			mb := NewMailbox()
			_, svc := startSMTP(t, mb)
			err := svc.Send(context.Background(), msg)
			if !errors.Is(err, mail.ErrUnsafeHeader) {
				t.Fatalf("err = %v, want ErrUnsafeHeader", err)
			}
			if got := mb.Sent(); len(got) != 0 {
				t.Fatalf("Sent() = %+v, want nothing", got)
			}
		})
	}
}
