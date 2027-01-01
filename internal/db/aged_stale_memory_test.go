package db

import (
	"context"
	"roboticus/internal/core"
	"testing"
	"time"
)

// TestRepairAgedStaleMemory pins the #11 stale-memory age-cap: long-demoted
// (memory_state='stale') episodic/semantic memory past the retention is pruned, while
// recent stale memory and ALL active memory are kept — the active brain is never touched.
func TestRepairAgedStaleMemory(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	// The cutoff is measured from DEMOTION (demoted_at), not creation: the window is a reversal
	// window for a demotion, so a row demoted today is retained even if it was created long ago.
	old := now.AddDate(0, 0, -60).Format("2006-01-02 15:04:05")   // demoted past the 45d cutoff
	recent := now.AddDate(0, 0, -5).Format("2006-01-02 15:04:05") // demoted within it

	exec := func(q string, args ...any) {
		if _, err := store.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO episodic_memory (id, classification, content, memory_state, created_at, demoted_at) VALUES (?,?,?,?,?,?)`, "ep-old-stale", "x", "c", "stale", old, old)
	exec(`INSERT INTO episodic_memory (id, classification, content, memory_state, created_at, demoted_at) VALUES (?,?,?,?,?,?)`, "ep-recent-stale", "x", "c", "stale", recent, recent)
	exec(`INSERT INTO episodic_memory (id, classification, content, memory_state, created_at, demoted_at) VALUES (?,?,?,?,?,?)`, "ep-old-active", "x", "c", "active", old, nil)
	exec(`INSERT INTO semantic_memory (id, category, key, value, memory_state, created_at, demoted_at) VALUES (?,?,?,?,?,?,?)`, "sm-old-stale", "c", "k", "v", "stale", old, old)

	removed, err := store.repairAgedStaleMemory(ctx, core.DefaultMemoryRetention(), now)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 2 {
		t.Fatalf("expected 2 aged-stale rows pruned (episodic+semantic), got %d", removed)
	}
	count := func(table, id string) int {
		var n int
		_ = store.QueryRowContext(ctx, `SELECT count(*) FROM `+table+` WHERE id = ?`, id).Scan(&n)
		return n
	}
	if count("episodic_memory", "ep-old-stale") != 0 {
		t.Error("old stale episodic must be pruned")
	}
	if count("episodic_memory", "ep-recent-stale") != 1 {
		t.Error("recent stale episodic must be kept (re-promotion window)")
	}
	if count("episodic_memory", "ep-old-active") != 1 {
		t.Error("old ACTIVE episodic must be kept — only the stale tier is pruned")
	}
	if count("semantic_memory", "sm-old-stale") != 0 {
		t.Error("old stale semantic must be pruned")
	}
}
