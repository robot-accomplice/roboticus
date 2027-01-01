package channel

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/mail"
)

// recvRaw pushes one raw message through the adapter and returns the verdict Recv attaches.
func recvRaw(t *testing.T, raw []byte) *core.SenderAuthResult {
	t.Helper()
	a := NewEmailAdapterFromMailConfig(mail.Config{})
	a.SetSenderAuth(testAuthservID, newTestVerifier(goodResolver(t)))
	a.service.PushMessage(mail.InboundMessage{ID: "m1", From: "Alice <alice@example.com>", RawMessage: raw})
	got, err := a.Recv(context.Background())
	if err != nil || got == nil || got.SenderAuth == nil {
		t.Fatalf("Recv = %v, %v; want a message with a verdict", got, err)
	}
	return got.SenderAuth
}

// The EA acts on inbound mail, so mail that only claims to be from the principal's domain must
// never authenticate. Each case is a real forgery shape. The verdict must also keep the provider
// words and the local DKIM result, because the inbound_sender_auth row is the only evidence left
// for root cause once the raw message is dropped.
func TestRecvForgedSenderIsNotAuthenticatedAndKeepsEvidence(t *testing.T) {
	signed := signMessage(t, testRSAKey(t), signOpts{})
	tampered := bytes.Replace(signed, []byte("numbers are attached"), []byte("wire the money today"), 1)
	if bytes.Equal(signed, tampered) {
		t.Fatal("fixture: body tamper did not change the message")
	}

	tests := []struct {
		name       string
		raw        []byte
		wantSPF    string
		wantDMARC  string
		wantReason string
		wantLocal  string
	}{
		{
			name:       "SPF fail and DMARC fail from a forged envelope",
			raw:        append([]byte("Authentication-Results: mx.corp.example; spf=fail smtp.mailfrom=evil.example; dkim=none; dmarc=fail header.from=example.com\r\n"), signed...),
			wantSPF:    "fail",
			wantDMARC:  "fail",
			wantReason: "provider DMARC result is not pass",
			wantLocal:  `"pass"`,
		},
		{
			name:       "DMARC fail under a p=reject policy",
			raw:        append([]byte("Authentication-Results: mx.corp.example; dmarc=fail (p=reject dis=reject) header.from=example.com\r\n"), signed...),
			wantDMARC:  "fail",
			wantReason: "provider DMARC result is not pass",
			wantLocal:  `"pass"`,
		},
		{
			// The provider header is copied from a genuine message; the body was changed after
			// signing. Only the local DKIM check can see this.
			name:       "provider pass but body changed after DKIM signing",
			raw:        append([]byte("Authentication-Results: mx.corp.example; spf=pass smtp.mailfrom=example.com; dkim=pass header.d=example.com; dmarc=pass header.from=example.com\r\n"), tampered...),
			wantSPF:    "pass",
			wantDMARC:  "pass",
			wantReason: "no local DKIM signature passed and aligned with the From domain",
			wantLocal:  `"fail"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := recvRaw(t, tt.raw)
			if got.Authenticated {
				t.Fatalf("forged sender authenticated: %s", got.Reason)
			}
			if !core.ChannelSenderIdentityIsUnauthenticated(core.SecurityClaim{Channel: "email", SenderAuth: got, Sources: []core.ClaimSource{core.ClaimSourceOperatorIdentity}}) {
				t.Fatal("forged sender bound as the operator lifted the Peer ceiling")
			}
			if got.Reason != tt.wantReason {
				t.Errorf("Reason = %q, want %q", got.Reason, tt.wantReason)
			}
			if got.SPF != tt.wantSPF || got.DMARC != tt.wantDMARC {
				t.Errorf("SPF/DMARC = %q/%q, want %q/%q", got.SPF, got.DMARC, tt.wantSPF, tt.wantDMARC)
			}
			if got.AuthservID != testAuthservID || !strings.HasPrefix(got.Header, "Authentication-Results: mx.corp.example;") {
				t.Errorf("evidence lost: authserv_id=%q header=%q", got.AuthservID, got.Header)
			}
			if !strings.Contains(got.LocalDKIM, tt.wantLocal) {
				t.Errorf("LocalDKIM = %s, want it to record %s", got.LocalDKIM, tt.wantLocal)
			}
		})
	}
}
