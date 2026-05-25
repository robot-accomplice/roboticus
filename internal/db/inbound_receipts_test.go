package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestInboundReceiptRepository_ClaimInboundMessageDeduplicatesPlatformMessage(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	repo := NewInboundReceiptRepository(store)
	ctx := context.Background()

	first, err := repo.ClaimInboundMessage(ctx, "telegram", "chat-1", "msg-1")
	if err != nil {
		t.Fatalf("first claim: %v", err)
	}
	if !first {
		t.Fatal("first claim should be processable")
	}

	second, err := repo.ClaimInboundMessage(ctx, "telegram", "chat-1", "msg-1")
	if err != nil {
		t.Fatalf("second claim: %v", err)
	}
	if second {
		t.Fatal("second claim should be treated as duplicate")
	}

	otherChat, err := repo.ClaimInboundMessage(ctx, "telegram", "chat-2", "msg-1")
	if err != nil {
		t.Fatalf("other chat claim: %v", err)
	}
	if !otherChat {
		t.Fatal("same message ID in another chat should be processable")
	}
}

func TestInboundReceiptRepository_EmptyMessageIDDoesNotBlockProcessing(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	repo := NewInboundReceiptRepository(store)

	for i := 0; i < 2; i++ {
		ok, err := repo.ClaimInboundMessage(context.Background(), "web", "chat-1", "")
		if err != nil {
			t.Fatalf("claim %d: %v", i+1, err)
		}
		if !ok {
			t.Fatalf("claim %d should remain processable without stable message ID", i+1)
		}
	}
}
