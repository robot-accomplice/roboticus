package mail

import (
	"context"
	"errors"
	"sync"
	"testing"
)

// stubLedger records claims and can be made to fail, so the service's behaviour under a broken
// outbox is testable rather than assumed.
type stubLedger struct {
	mu       sync.Mutex
	claimed  map[string]bool
	released []string
	err      error
}

func newStubLedger() *stubLedger { return &stubLedger{claimed: map[string]bool{}} }

func (l *stubLedger) ClaimSend(_ context.Context, key, _ string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return false, l.err
	}
	if l.claimed[key] {
		return false, nil
	}
	l.claimed[key] = true
	return true, nil
}

func (l *stubLedger) ReleaseSend(_ context.Context, key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.claimed, key)
	l.released = append(l.released, key)
}

func ledgerService(t *testing.T, l SendLedger) *Service {
	t.Helper()
	// No SMTP host is reachable, so smtpSend always fails. That is what makes the CLAIM observable
	// on its own: a send that was allowed reaches the dial and fails there, a send that was skipped
	// returns nil without ever getting that far.
	svc := NewService(Config{FromAddress: "agent@example.com", SMTPHost: "127.0.0.1", SMTPPort: 1})
	svc.SetSendLedger(l)
	return svc
}

// The core contract: the same logical message must not be handed to SMTP twice. A skipped duplicate
// returns nil (nothing went wrong -- the message was already sent), while an allowed send reaches
// the unreachable SMTP host and errors.
func TestSend_DuplicateKeyIsSkipped(t *testing.T) {
	l := newStubLedger()
	l.claimed["turn-1:call-1"] = true // already sent
	svc := ledgerService(t, l)

	err := svc.Send(context.Background(), OutboundMessage{
		To: "ops@example.com", Body: "hello", IdempotencyKey: "turn-1:call-1",
	})
	if err != nil {
		t.Errorf("a duplicate is not an error, it is a message already delivered: %v", err)
	}
}

// ...and a first send is NOT skipped. Without this the test above passes for a service that refuses
// to send anything at all.
func TestSend_FirstSendIsAllowedThrough(t *testing.T) {
	svc := ledgerService(t, newStubLedger())

	err := svc.Send(context.Background(), OutboundMessage{
		To: "ops@example.com", Body: "hello", IdempotencyKey: "turn-1:call-1",
	})
	if err == nil {
		t.Fatal("the send was allowed through, so it must reach the unreachable SMTP host and fail; a nil error means it was silently skipped")
	}
}

// A failed send must RELEASE its claim. Otherwise the message's own failed attempt locks out its
// retry, and one SMTP blip becomes permanent silent mail loss -- caused by the dedup.
func TestSend_FailedSendReleasesTheClaim(t *testing.T) {
	l := newStubLedger()
	svc := ledgerService(t, l)
	const key = "turn-1:call-1"

	if err := svc.Send(context.Background(), OutboundMessage{To: "ops@example.com", Body: "x", IdempotencyKey: key}); err == nil {
		t.Fatal("the SMTP host is unreachable; this send must fail")
	}
	l.mu.Lock()
	released := len(l.released) == 1 && l.released[0] == key
	l.mu.Unlock()
	if !released {
		t.Errorf("the claim for a send that never went out was not released (%v): its own retry would be suppressed", l.released)
	}
}

// A message with NO key cannot be deduped, and must still be sent. Refusing it would break every
// caller that has no idempotency key to offer.
func TestSend_NoKeyMeansNoDedupNotNoSend(t *testing.T) {
	l := newStubLedger()
	l.claimed[""] = true // even if something claimed the empty key, it must not gate anything
	svc := ledgerService(t, l)

	if err := svc.Send(context.Background(), OutboundMessage{To: "ops@example.com", Body: "x"}); err == nil {
		t.Error("a keyed-less message must be sent unconditionally; a nil error means it was skipped")
	}
}

// A BROKEN outbox must not stop mail. Refusing to send when the ledger is unreachable turns a
// database blip into silent mail loss, and a lost message the operator was waiting for is worse
// than a duplicate they can see and delete. This is the deliberate direction of the trade.
func TestSend_LedgerErrorSendsAnywayRatherThanLosingTheMessage(t *testing.T) {
	l := newStubLedger()
	l.err = errors.New("outbox unavailable")
	svc := ledgerService(t, l)

	if err := svc.Send(context.Background(), OutboundMessage{
		To: "ops@example.com", Body: "x", IdempotencyKey: "turn-1:call-1",
	}); err == nil {
		t.Error("with the outbox broken the message must still go out; a nil error means it was silently dropped")
	}
}

// No ledger at all is the CLI/smoke/test configuration. It must behave exactly as before.
func TestSend_NoLedgerIsUnchangedBehaviour(t *testing.T) {
	svc := NewService(Config{FromAddress: "agent@example.com", SMTPHost: "127.0.0.1", SMTPPort: 1})

	if err := svc.Send(context.Background(), OutboundMessage{
		To: "ops@example.com", Body: "x", IdempotencyKey: "turn-1:call-1",
	}); err == nil {
		t.Error("with no ledger wired the send is unconditional and must reach SMTP")
	}
}
