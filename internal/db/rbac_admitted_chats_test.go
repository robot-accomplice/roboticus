package db

import (
	"context"
	"testing"
)

// The admitted-chats table is the live gate for in-chat group onboarding (F18): admitting a
// chat makes IsChatAdmitted true; an un-admitted chat is a clean false (never a fail-open
// error); revoke reverses it; admit is idempotent.
func TestRBAC_AdmittedChats(t *testing.T) {
	store := testTempStore(t)
	repo := NewRBACRepository(store)
	ctx := context.Background()

	if ok, err := repo.IsChatAdmitted(ctx, "telegram", "-100123"); err != nil || ok {
		t.Fatalf("unadmitted chat: ok=%v err=%v, want false/nil", ok, err)
	}

	if err := repo.AdmitChat(ctx, "telegram", "-100123", "operator-42"); err != nil {
		t.Fatalf("AdmitChat: %v", err)
	}
	// Idempotent: re-admitting keeps the original admitter, no error.
	if err := repo.AdmitChat(ctx, "telegram", "-100123", "someone-else"); err != nil {
		t.Fatalf("AdmitChat (re): %v", err)
	}

	if ok, err := repo.IsChatAdmitted(ctx, "telegram", "-100123"); err != nil || !ok {
		t.Fatalf("admitted chat: ok=%v err=%v, want true/nil", ok, err)
	}
	// Channel-scoped: the same id on another channel is not admitted.
	if ok, _ := repo.IsChatAdmitted(ctx, "discord", "-100123"); ok {
		t.Error("admission must be channel-scoped")
	}

	list, err := repo.ListAdmittedChats(ctx, "telegram")
	if err != nil || len(list) != 1 || list[0].ChatID != "-100123" {
		t.Fatalf("ListAdmittedChats = %v, err=%v", list, err)
	}
	// The admitter is READABLE (not a write-only column) and idempotent re-admit kept the
	// ORIGINAL admitter, not "someone-else".
	if list[0].AdmittedBy != "operator-42" {
		t.Errorf("admitted_by = %q, want operator-42 (idempotent re-admit must keep the original)", list[0].AdmittedBy)
	}

	if err := repo.RevokeChatAdmission(ctx, "telegram", "-100123", "operator-42"); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if ok, _ := repo.IsChatAdmitted(ctx, "telegram", "-100123"); ok {
		t.Error("revoked chat must no longer be admitted")
	}
}
