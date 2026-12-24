package db

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestPeerReceiptRepository_RecordQueryAndVerifyBinding(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	repo := NewPeerReceiptRepository(store)
	cardBytes := []byte(`{"name":"tiny-peer","url":"https://peer.tiny.place","version":"1.0"}`)
	msgBytes := []byte(`{"task":"summarize invoice #42"}`)
	now := time.Date(2026, 12, 24, 16, 0, 0, 0, time.UTC)

	rec, err := repo.Record(ctx, PeerInteractionReceipt{
		PeerHandle:           "alice.tiny.place",
		AgentCardFingerprint: ComputeAgentCardFingerprint(cardBytes),
		Capability:           "invoice.summarize",
		GateDecision:         "require_approval",
		GateReason:           "external peer invocation requires operator sign-off",
		AgencyDecisionID:     "agd_123",
		ApprovalRequestID:    "apr_456",
		MessageDigest:        ComputeMessageDigest(msgBytes),
		SettlementRef:        "x402:0xabc123",
		Outcome:              "pending",
		IssuedAt:             now.Format(time.RFC3339),
		ExpiresAt:            now.Add(15 * time.Minute).Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("Record: %v", err)
	}
	if rec.ID == "" {
		t.Fatal("expected generated receipt ID")
	}

	loaded, err := repo.Get(ctx, rec.ID)
	if err != nil || loaded == nil {
		t.Fatalf("Get(%s) = (%v, %v), want receipt", rec.ID, loaded, err)
	}
	if loaded.SettlementRef != "x402:0xabc123" || loaded.AgencyDecisionID != "agd_123" {
		t.Fatalf("unexpected loaded receipt: %+v", loaded)
	}

	if err := VerifyPeerReceiptBinding(*loaded, cardBytes, msgBytes, now.Add(5*time.Minute)); err != nil {
		t.Fatalf("VerifyPeerReceiptBinding valid: %v", err)
	}
	if err := VerifyPeerReceiptBinding(*loaded, []byte(`{"name":"tampered"}`), msgBytes, now.Add(5*time.Minute)); err == nil {
		t.Fatal("expected Agent Card mismatch to fail verification")
	}
	if err := VerifyPeerReceiptBinding(*loaded, cardBytes, []byte(`{"task":"tampered"}`), now.Add(5*time.Minute)); err == nil {
		t.Fatal("expected message digest mismatch to fail verification")
	}
	if err := VerifyPeerReceiptBinding(*loaded, cardBytes, msgBytes, now.Add(20*time.Minute)); err == nil {
		t.Fatal("expected expired receipt to fail verification")
	}

	// Approving after expiry must fail closed.
	if err := repo.UpdateOutcome(ctx, rec.ID, "approved", "operator:jon", "", now.Add(20*time.Minute)); err == nil {
		t.Fatal("expected UpdateOutcome to reject approval after expiry")
	}
	// Approving before expiry succeeds.
	if err := repo.UpdateOutcome(ctx, rec.ID, "approved", "operator:jon", "x402:0xdef456", now.Add(5*time.Minute)); err != nil {
		t.Fatalf("UpdateOutcome before expiry: %v", err)
	}

	list, err := repo.List(ctx, PeerReceiptFilter{
		PeerHandle:    "alice.tiny.place",
		Outcome:       "approved",
		SettlementRef: "x402:0xdef456",
	})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 || list[0].DecidedBy != "operator:jon" {
		t.Fatalf("List = %+v, want 1 approved receipt decided by operator:jon", list)
	}
}

func TestPeerReceiptRepository_SettlementNeverOverridesDeniedGate(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "receipts-deny.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	repo := NewPeerReceiptRepository(store)
	base := PeerInteractionReceipt{
		PeerHandle:           "bob.tiny.place",
		AgentCardFingerprint: ComputeAgentCardFingerprint([]byte(`{"name":"bob"}`)),
		Capability:           "wallet.transfer",
		GateDecision:         "deny",
		MessageDigest:        ComputeMessageDigest([]byte(`{"amount":"100"}`)),
		SettlementRef:        "x402:0xpaid",
		Outcome:              "approved",
	}
	if _, err := repo.Record(ctx, base); err == nil {
		t.Fatal("expected Record to reject approved outcome when gate_decision=deny even with settlement_ref")
	}

	base.Outcome = "refused"
	rec, err := repo.Record(ctx, base)
	if err != nil {
		t.Fatalf("Record refused: %v", err)
	}
	if err := repo.UpdateOutcome(ctx, rec.ID, "approved", "operator:jon", "x402:0xpaid", time.Now().UTC()); err == nil {
		t.Fatal("expected UpdateOutcome to reject approving a denied gate decision")
	}
}
