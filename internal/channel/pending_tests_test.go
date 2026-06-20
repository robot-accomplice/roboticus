package channel

import (
	"testing"
	"time"
)

// TestPendingTestRegistry_RegisterThenConfirm proves the core round-trip: an
// awaiting test registered for a recipient is confirmed when a matching inbound
// (same platform + same sender) arrives inside the window. This is the WHY of the
// feature — the dashboard's "two-way confirmed" depends on this correlation.
func TestPendingTestRegistry_RegisterThenConfirm(t *testing.T) {
	r := NewPendingTestRegistry()
	r.Register("telegram", "42", "tok1")

	confirmed := r.Correlate(InboundMessage{Platform: "telegram", SenderID: "42", Content: "yes"})
	if !confirmed {
		t.Fatal("a matching inbound from the test recipient must confirm the test")
	}
	pt := r.Snapshot()["telegram"]
	if pt.Status != TestConfirmed {
		t.Fatalf("status = %q, want confirmed", pt.Status)
	}
	if !pt.Confirmed || pt.ConfirmedAt.IsZero() {
		t.Error("confirmed test must record a ConfirmedAt timestamp")
	}
}

// TestPendingTestRegistry_TokenMatchConfirms proves the bonus signal: even when the
// inbound sender id does not line up with the outbound recipient, a token-in-content
// match still confirms (covers adapters that normalize sender ids differently).
func TestPendingTestRegistry_TokenMatchConfirms(t *testing.T) {
	r := NewPendingTestRegistry()
	r.Register("signal", "+15551112222", "ZZ99")

	if !r.Correlate(InboundMessage{Platform: "signal", SenderID: "different", Content: "re: [test ZZ99]"}) {
		t.Fatal("a token-in-content match must confirm the test")
	}
	if r.Snapshot()["signal"].Status != TestConfirmed {
		t.Fatal("token match should set status confirmed")
	}
}

// TestPendingTestRegistry_NonMatchingInboundIgnored proves correlation is precise:
// inbound from the wrong sender (and without the token) leaves the test awaiting and
// — critically — Correlate never claims to have consumed the message. A real user
// message must never be swallowed by the test machinery.
func TestPendingTestRegistry_NonMatchingInboundIgnored(t *testing.T) {
	r := NewPendingTestRegistry()
	r.Register("telegram", "42", "tok1")

	if r.Correlate(InboundMessage{Platform: "telegram", SenderID: "999", Content: "unrelated"}) {
		t.Fatal("inbound from a different sender must not confirm the test")
	}
	if r.Snapshot()["telegram"].Status != TestAwaiting {
		t.Fatal("a non-matching inbound must leave the test awaiting")
	}

	// An inbound on a different platform must also be ignored.
	if r.Correlate(InboundMessage{Platform: "whatsapp", SenderID: "42", Content: "hi"}) {
		t.Fatal("inbound on a different platform must not confirm a telegram test")
	}
}

// TestPendingTestRegistry_WindowExpiry proves a reply that arrives after the window
// does not confirm, and the test resolves to timeout rather than confirming stale.
func TestPendingTestRegistry_WindowExpiry(t *testing.T) {
	r := NewPendingTestRegistry()
	r.Register("telegram", "42", "tok1")
	// Backdate the start past the window.
	r.mu.Lock()
	pt := r.byPlat["telegram"]
	pt.StartedAt = time.Now().Add(-PendingTestWindow - time.Minute)
	r.byPlat["telegram"] = pt
	r.mu.Unlock()

	if r.Correlate(InboundMessage{Platform: "telegram", SenderID: "42", Content: "late reply"}) {
		t.Fatal("a reply past the window must not confirm")
	}
	if got := r.Snapshot()["telegram"].Status; got != TestTimeout {
		t.Fatalf("expired test status = %q, want timeout", got)
	}
}

// TestPendingTestRegistry_ExpireStale proves the sweep downgrades awaiting tests
// past the window to timeout so they don't sit awaiting forever, and reports change.
func TestPendingTestRegistry_ExpireStale(t *testing.T) {
	r := NewPendingTestRegistry()
	r.Register("telegram", "42", "tok1")

	if r.ExpireStale() {
		t.Fatal("a fresh awaiting test must not be expired")
	}
	r.mu.Lock()
	pt := r.byPlat["telegram"]
	pt.StartedAt = time.Now().Add(-PendingTestWindow - time.Second)
	r.byPlat["telegram"] = pt
	r.mu.Unlock()

	if !r.ExpireStale() {
		t.Fatal("ExpireStale must report a change when it times out a stale test")
	}
	if r.Snapshot()["telegram"].Status != TestTimeout {
		t.Fatal("stale awaiting test must become timeout")
	}
}

// TestPendingTestRegistry_Cancel proves the dashboard Cancel button path: an
// awaiting test cancels, a subsequent matching inbound no longer confirms, and a
// second cancel is a no-op (returns false) rather than an error.
func TestPendingTestRegistry_Cancel(t *testing.T) {
	r := NewPendingTestRegistry()
	r.Register("telegram", "42", "tok1")

	if !r.Cancel("telegram") {
		t.Fatal("cancelling an awaiting test must report true")
	}
	if r.Snapshot()["telegram"].Status != TestCancelled {
		t.Fatal("cancelled test must have status cancelled")
	}
	if r.Correlate(InboundMessage{Platform: "telegram", SenderID: "42", Content: "reply"}) {
		t.Fatal("a cancelled test must not be confirmed by a later inbound")
	}
	if r.Cancel("telegram") {
		t.Fatal("cancelling an already-cancelled test must be a no-op (false)")
	}
	if r.Cancel("nonexistent") {
		t.Fatal("cancelling an unknown platform must be a no-op (false)")
	}
}

// TestPendingTestRegistry_ReRegisterSupersedes proves re-testing a platform replaces
// the prior test (newest click is the one the operator watches).
func TestPendingTestRegistry_ReRegisterSupersedes(t *testing.T) {
	r := NewPendingTestRegistry()
	r.Register("telegram", "42", "tok1")
	r.Register("telegram", "42", "tok2")
	if got := r.Snapshot()["telegram"].Token; got != "tok2" {
		t.Fatalf("re-register token = %q, want tok2", got)
	}
}

// TestNewToken proves tokens are non-empty and distinct across calls so two
// concurrent tests can be told apart in message content.
func TestNewToken(t *testing.T) {
	a, b := NewToken(), NewToken()
	if a == "" || b == "" {
		t.Fatal("tokens must be non-empty")
	}
	if a == b {
		t.Fatal("tokens should differ across calls")
	}
}
