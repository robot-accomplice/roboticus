package db

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/core"
)

const retentionTestTS = "2006-01-02 15:04:05"

func ptrInt(v int) *int { return &v }

// pinDecisions is the app scenario behind KOP-286: a project pins its "decision" memories so they
// never age out, while every other category keeps the default lifecycle.
func pinDecisions(tier string) core.MemoryRetentionConfig {
	r := core.DefaultMemoryRetention()
	r.Overrides = []core.MemoryRetentionOverride{
		{Tier: tier, Category: "decision", ColdDays: ptrInt(0), StaleDays: ptrInt(0)},
	}
	return r
}

func memoryState(t *testing.T, s *Store, table, id string) string {
	t.Helper()
	var state string
	if err := s.QueryRowContext(context.Background(),
		"SELECT memory_state FROM "+table+" WHERE id = ?", id).Scan(&state); err != nil {
		t.Fatalf("%s %s: %v", table, id, err)
	}
	return state
}

func rowExists(t *testing.T, s *Store, table, id string) bool {
	t.Helper()
	var n int
	if err := s.QueryRowContext(context.Background(),
		"SELECT COUNT(*) FROM "+table+" WHERE id = ?", id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

// Cold demotion: an overridden category with cold_days=0 must not be demoted after 200 days
// uncontacted, while another category in the same table still is. WHY: an app pins project
// decisions so they never age out; the pin must not leak to other categories.
func TestRepairColdMemory_OverrideDisablesDemotionPerCategory(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	old := time.Now().UTC().AddDate(0, 0, -200).Format(retentionTestTS)

	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := store.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO semantic_memory (id, category, key, value, memory_state, created_at, last_contacted_at) VALUES ('sem-pinned','decision','k1','v','active',?,?)`, old, old)
	exec(`INSERT INTO semantic_memory (id, category, key, value, memory_state, created_at, last_contacted_at) VALUES ('sem-other','note','k2','v','active',?,?)`, old, old)
	exec(`INSERT INTO episodic_memory (id, classification, content, memory_state, created_at, last_contacted_at) VALUES ('ep-pinned','decision','c','active',?,?)`, old, old)
	exec(`INSERT INTO episodic_memory (id, classification, content, memory_state, created_at, last_contacted_at) VALUES ('ep-other','fact','c','active',?,?)`, old, old)

	// Semantic override: only the semantic decision row is pinned.
	if _, err := store.repairColdMemory(ctx, pinDecisions(core.MemoryTierSemantic.String()), time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := memoryState(t, store, "semantic_memory", "sem-pinned"); got != "active" {
		t.Errorf("pinned semantic decision state = %q, want active", got)
	}
	if got := memoryState(t, store, "semantic_memory", "sem-other"); got != "stale" {
		t.Errorf("other semantic category state = %q, want stale (default rule)", got)
	}
	// A semantic override must not pin the episodic row with the same category name.
	if got := memoryState(t, store, "episodic_memory", "ep-pinned"); got != "stale" {
		t.Errorf("episodic decision state = %q, want stale (override was for the semantic tier)", got)
	}
}

func TestRepairColdMemory_EpisodicOverrideKeysOnClassification(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	old := time.Now().UTC().AddDate(0, 0, -200).Format(retentionTestTS)
	for _, r := range [][2]string{{"ep-pinned", "decision"}, {"ep-other", "fact"}} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO episodic_memory (id, classification, content, memory_state, created_at, last_contacted_at) VALUES (?,?,?,?,?,?)`,
			r[0], r[1], "c", "active", old, old); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.repairColdMemory(ctx, pinDecisions(core.MemoryTierEpisodic.String()), time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := memoryState(t, store, "episodic_memory", "ep-pinned"); got != "active" {
		t.Errorf("pinned episodic classification state = %q, want active", got)
	}
	if got := memoryState(t, store, "episodic_memory", "ep-other"); got != "stale" {
		t.Errorf("other episodic classification state = %q, want stale", got)
	}
}

// A non-zero override replaces the global window for its category only.
func TestRepairColdMemory_OverrideWithLongerWindow(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	at150 := time.Now().UTC().AddDate(0, 0, -150).Format(retentionTestTS)
	for _, r := range [][2]string{{"long", "decision"}, {"short", "note"}} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO semantic_memory (id, category, key, value, memory_state, created_at, last_contacted_at) VALUES (?,?,?,?,?,?,?)`,
			r[0], r[1], "k"+r[0], "v", "active", at150, at150); err != nil {
			t.Fatal(err)
		}
	}
	cfg := core.DefaultMemoryRetention()
	cfg.Overrides = []core.MemoryRetentionOverride{{Tier: core.MemoryTierSemantic.String(), Category: "decision", ColdDays: ptrInt(365)}}
	if _, err := store.repairColdMemory(ctx, cfg, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := memoryState(t, store, "semantic_memory", "long"); got != "active" {
		t.Errorf("category with 365-day window state = %q, want active at 150 days", got)
	}
	if got := memoryState(t, store, "semantic_memory", "short"); got != "stale" {
		t.Errorf("default-window category state = %q, want stale at 150 days", got)
	}
}

// Prune: stale_days=0 keeps a long-demoted row of the overridden category while another category
// past the default window is deleted.
func TestRepairAgedStaleMemory_OverrideDisablesPrunePerCategory(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	old := time.Now().UTC().AddDate(0, 0, -200).Format(retentionTestTS)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := store.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO semantic_memory (id, category, key, value, memory_state, created_at, demoted_at) VALUES ('sem-pinned','decision','k1','v','stale',?,?)`, old, old)
	exec(`INSERT INTO semantic_memory (id, category, key, value, memory_state, created_at, demoted_at) VALUES ('sem-other','note','k2','v','stale',?,?)`, old, old)
	exec(`INSERT INTO episodic_memory (id, classification, content, memory_state, created_at, demoted_at) VALUES ('ep-pinned','decision','c','stale',?,?)`, old, old)
	exec(`INSERT INTO episodic_memory (id, classification, content, memory_state, created_at, demoted_at) VALUES ('ep-other','fact','c','stale',?,?)`, old, old)

	if _, err := store.repairAgedStaleMemory(ctx, pinDecisions(core.MemoryTierSemantic.String()), time.Now()); err != nil {
		t.Fatal(err)
	}
	if !rowExists(t, store, "semantic_memory", "sem-pinned") {
		t.Error("pinned semantic decision was pruned, want kept")
	}
	if rowExists(t, store, "semantic_memory", "sem-other") {
		t.Error("other semantic category survived the default 45-day window, want pruned")
	}
	if rowExists(t, store, "episodic_memory", "ep-pinned") {
		t.Error("episodic decision survived: a semantic override must not pin the episodic tier")
	}

	// Episodic override on a fresh table state.
	exec(`INSERT INTO episodic_memory (id, classification, content, memory_state, created_at, demoted_at) VALUES ('ep-pinned2','decision','c','stale',?,?)`, old, old)
	if _, err := store.repairAgedStaleMemory(ctx, pinDecisions(core.MemoryTierEpisodic.String()), time.Now()); err != nil {
		t.Fatal(err)
	}
	if !rowExists(t, store, "episodic_memory", "ep-pinned2") {
		t.Error("pinned episodic classification was pruned, want kept")
	}
	if rowExists(t, store, "episodic_memory", "ep-other") {
		t.Error("other episodic classification survived, want pruned")
	}
}

// The whole sweep: RunHygiene must carry the override from RetentionPolicy to both passes, so a
// pinned row survives demotion AND pruning even 400 days on.
func TestRunHygiene_MemoryOverrideKeepsPinnedCategoryEndToEnd(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	old := now.AddDate(0, 0, -200).Format(retentionTestTS)
	for _, r := range [][2]string{{"pinned", "decision"}, {"other", "note"}} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO semantic_memory (id, category, key, value, memory_state, created_at, last_contacted_at) VALUES (?,?,?,?,?,?,?)`,
			r[0], r[1], "k"+r[0], "v", "active", old, old); err != nil {
			t.Fatal(err)
		}
	}
	cfg := pinDecisions(core.MemoryTierSemantic.String())
	policy := RetentionPolicy{Memory: &cfg}
	for _, at := range []time.Time{now, now.AddDate(0, 0, 400)} {
		if _, err := store.RunHygiene(ctx, policy, at); err != nil {
			t.Fatal(err)
		}
	}
	if !rowExists(t, store, "semantic_memory", "pinned") || memoryState(t, store, "semantic_memory", "pinned") != "active" {
		t.Error("pinned decision must stay active and present through demotion and prune sweeps")
	}
	if rowExists(t, store, "semantic_memory", "other") {
		t.Error("unpinned category must age out through the default lifecycle")
	}
}
