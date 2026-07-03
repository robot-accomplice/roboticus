package db

import (
	"context"
	"path/filepath"
	"testing"
)

// The passive username directory is what lets an operator onboard by @handle: the
// daemon records (channel, @handle) -> sender_id from messages it sees, and /grant
// resolves the handle against it. This locks: case-insensitive + '@'-insensitive
// matching, last-seen-wins upsert (a handle that moves to a new id resolves to the
// new id), channel scoping, and an unseen handle resolving to "" (so /grant refuses
// rather than granting to an unknown target).
func TestChannelUsernameDirectory(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "usernames.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	repo := NewRBACRepository(store)
	ctx := context.Background()

	// Unseen handle -> "" (no error): the caller surfaces an explicit refusal.
	if id, err := repo.LookupSenderIDByUsername(ctx, "telegram", "@alice"); err != nil || id != "" {
		t.Fatalf("unseen handle: id=%q err=%v, want \"\" nil", id, err)
	}

	// Record with an '@' and mixed case; resolve case-insensitively and either way.
	if err := repo.RecordChannelUsername(ctx, "telegram", "@Alice", "111"); err != nil {
		t.Fatalf("record: %v", err)
	}
	for _, q := range []string{"@alice", "alice", "ALICE", "@Alice"} {
		if id, err := repo.LookupSenderIDByUsername(ctx, "telegram", q); err != nil || id != "111" {
			t.Fatalf("lookup %q: id=%q err=%v, want 111", q, id, err)
		}
	}

	// Last-seen wins: the same handle re-observed on a new id resolves to the new id
	// (a Telegram username can be reassigned to a different account).
	if err := repo.RecordChannelUsername(ctx, "telegram", "alice", "222"); err != nil {
		t.Fatalf("re-record: %v", err)
	}
	if id, _ := repo.LookupSenderIDByUsername(ctx, "telegram", "alice"); id != "222" {
		t.Fatalf("last-seen-wins: got %q, want 222", id)
	}

	// Channel-scoped: the same handle on another channel is a distinct directory entry.
	if id, _ := repo.LookupSenderIDByUsername(ctx, "discord", "alice"); id != "" {
		t.Fatalf("channel scoping: discord/alice should be unseen, got %q", id)
	}

	// A missing handle or sender id is a no-op (no partial rows written).
	if err := repo.RecordChannelUsername(ctx, "telegram", "", "333"); err != nil {
		t.Fatalf("empty username record must be a no-op, got %v", err)
	}
	if err := repo.RecordChannelUsername(ctx, "telegram", "bob", ""); err != nil {
		t.Fatalf("empty sender record must be a no-op, got %v", err)
	}
	if id, _ := repo.LookupSenderIDByUsername(ctx, "telegram", "bob"); id != "" {
		t.Fatalf("no-op record must not create a row, got %q", id)
	}
}
