package channel

import (
	"context"
	"testing"

	"roboticus/internal/mail"
)

const (
	testAuthservID  = "mx.corp.example"
	genuinePass     = "Authentication-Results: mx.corp.example; dmarc=pass header.from=example.com\r\n"
	genuineFail     = "Authentication-Results: mx.corp.example; dmarc=fail header.from=example.com\r\n"
	otherServerPass = "Authentication-Results: mx.attacker.example; dmarc=pass header.from=example.com\r\n"
)

// recvVerdict pushes raw through the adapter and returns what Recv reports. The message carries a
// valid, aligned local DKIM signature, so only the provider header decides the outcome.
func recvVerdict(t *testing.T, headersOnTop string) *InboundMessageAuth {
	t.Helper()
	signed := signMessage(t, testRSAKey(t), signOpts{})
	a := NewEmailAdapterFromMailConfig(mail.Config{})
	a.SetSenderAuth(testAuthservID, newTestVerifier(goodResolver(t)))
	a.service.PushMessage(mail.InboundMessage{
		ID: "m1", From: "Alice <alice@example.com>", RawMessage: append([]byte(headersOnTop), signed...),
	})
	got, err := a.Recv(context.Background())
	if err != nil || got == nil {
		t.Fatalf("Recv = %v, %v", got, err)
	}
	if got.SenderAuth == nil {
		t.Fatal("Recv returned no SenderAuth: a missing verdict must still be recorded")
	}
	return &InboundMessageAuth{got.SenderAuth.Authenticated, got.SenderAuth.Reason, got.SenderAuth.Header}
}

type InboundMessageAuth struct {
	Authenticated bool
	Reason        string
	Header        string
}

// Positive control: proves the fixture CAN authenticate, so the negative cases below are not
// passing for an unrelated reason.
func TestRecvAuthenticatesGenuineProviderHeader(t *testing.T) {
	if got := recvVerdict(t, genuinePass); !got.Authenticated {
		t.Fatalf("control fixture not authenticated: %s", got.Reason)
	}
}

// The receiving provider prepends its own header, so the genuine one is the topmost. A sender can
// only add headers BELOW it. The forged pass must never override the genuine fail.
func TestRecvForgedAuthenticationResultsBelowGenuineIsNotAuthenticated(t *testing.T) {
	got := recvVerdict(t, genuineFail+genuinePass)
	if got.Authenticated {
		t.Fatalf("forged header below the genuine one authenticated the sender: %s", got.Reason)
	}
}

func TestRecvNoHeaderFromConfiguredAuthservIDIsNotAuthenticated(t *testing.T) {
	for name, hdr := range map[string]string{
		"no header at all":         "",
		"header from another host": otherServerPass,
	} {
		t.Run(name, func(t *testing.T) {
			if got := recvVerdict(t, hdr); got.Authenticated {
				t.Fatalf("authenticated without a header from %q: %s", testAuthservID, got.Reason)
			}
		})
	}
}
