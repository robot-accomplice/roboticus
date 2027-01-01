package db

import (
	"context"
	"roboticus/internal/core"
	"testing"
	"time"
)

// TestRepairColdMemory_DemotesUncontactedNotRecalled pins the operator's retention principle
// (2026-06-29): memory earns its place by CONTACT, not creation age. An OLD memory that has been
// recalled (MarkContacted) must SURVIVE the cold-demotion, while an equally-old memory that has
// not been recalled or reinforced is demoted to stale to make space; a fresh memory is untouched.
// WHY it matters: pruning by creation age would evict frequently-used old memories — exactly what
// "must not compromise memory" forbids.
func TestRepairColdMemory_DemotesUncontactedNotRecalled(t *testing.T) {
	store := testStore(t)
	repo := NewMemoryRepository(store)
	ctx := context.Background()

	for _, id := range []string{"cold", "warm", "fresh"} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO episodic_memory (id, classification, content, importance) VALUES (?, ?, ?, ?)`,
			id, "observation", "note "+id, 5); err != nil {
			t.Fatalf("store %s: %v", id, err)
		}
	}

	// Age 'cold' and 'warm' past the cold window (both created and last-contacted long ago).
	old := time.Now().AddDate(0, 0, -(core.DefaultMemoryColdDays + 10)).UTC().Format("2006-01-02 15:04:05")
	if _, err := store.ExecContext(ctx,
		"UPDATE episodic_memory SET created_at = ?, last_contacted_at = ? WHERE id IN ('cold','warm')", old, old); err != nil {
		t.Fatalf("age rows: %v", err)
	}
	// 'warm' was just recalled -> contact resets its clock; it must survive despite being old.
	if err := repo.MarkContacted(ctx, "episodic_memory", []string{"warm"}); err != nil {
		t.Fatalf("mark contacted: %v", err)
	}

	demoted, err := store.repairColdMemory(ctx, core.DefaultMemoryRetention(), time.Now())
	if err != nil {
		t.Fatalf("repairColdMemory: %v", err)
	}
	if demoted != 1 {
		t.Errorf("expected exactly 1 cold demotion, got %d", demoted)
	}
	if st := episodicState(t, store, "cold"); st != "stale" {
		t.Errorf("cold (old, never recalled) must be demoted to stale, got %q", st)
	}
	if st := episodicState(t, store, "warm"); st != "active" {
		t.Errorf("warm (old but recalled) must stay active — recall resets the contact clock, got %q", st)
	}
	if st := episodicState(t, store, "fresh"); st != "active" {
		t.Errorf("fresh memory must stay active, got %q", st)
	}
}

func episodicState(t *testing.T, store *Store, id string) string {
	t.Helper()
	var state string
	if err := store.QueryRowContext(context.Background(),
		"SELECT memory_state FROM episodic_memory WHERE id = ?", id).Scan(&state); err != nil {
		t.Fatalf("read state for %s: %v", id, err)
	}
	return state
}
