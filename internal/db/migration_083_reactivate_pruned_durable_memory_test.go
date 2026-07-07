package db

import "testing"

// TestMigration083ReactivatesDecayPrunedDurableMemory proves migration 083 gives a
// SECOND CHANCE to durable memory that was pruned purely by confidence/importance
// decay while recall ignored the durable tiers (the bug fixed in v1.4.2 #181). It
// must re-activate ONLY decay-pruned entries ('low confidence' semantic, 'low
// importance and old' episodic), lifting them above the prune floor so the
// now-working recall + reinforce-on-recall can keep the useful ones. It must NOT
// touch entries pruned for a real reason (superseded / deduped / derivable — those
// are correct losses) and must leave already-active memory untouched. Reproduces
// the upgraded-DB path by rewinding schema_version below 083 and re-running
// migrations.
func TestMigration083ReactivatesDecayPrunedDurableMemory(t *testing.T) {
	store := testStore(t)

	seedSem := func(id, key, value string, conf float64, state, reason string) {
		t.Helper()
		if _, err := store.writeDB.Exec(
			`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state, state_reason)
			 VALUES (?, 'identity', ?, ?, ?, ?, ?)`,
			id, key, value, conf, state, reason); err != nil {
			t.Fatalf("seed semantic %s: %v", id, err)
		}
	}
	seedEpi := func(id, content string, imp int, state, reason string) {
		t.Helper()
		if _, err := store.writeDB.Exec(
			`INSERT INTO episodic_memory (id, classification, content, importance, memory_state, state_reason)
			 VALUES (?, 'fact', ?, ?, ?, ?)`,
			id, content, imp, state, reason); err != nil {
			t.Fatalf("seed episodic %s: %v", id, err)
		}
	}

	// Decay-pruned durable memory — MUST be re-activated (the bug's victims).
	seedSem("s-decay", "origin", "Duncan's origin story", 0.10, "pruned", "low confidence")
	seedEpi("e-decay", "an early foundational episode", 1, "pruned", "low importance and old")
	// Pruned for a real reason — MUST stay pruned (correct losses).
	seedSem("s-superseded", "seat", "stale seat preference", 0.10, "pruned", "superseded by newer entry")
	seedSem("s-deduped", "food", "duplicate fact", 0.10, "pruned", "within-tier duplicate")
	seedEpi("e-derivable", "a tool output", 1, "pruned", "derivable tool output")
	// Already active — MUST be untouched (value signals preserved, not clamped to a floor).
	seedSem("s-active", "role", "current role", 0.50, "active", "")
	seedEpi("e-active", "an active episode", 5, "active", "")

	// Rewind below 083 and re-run migrations so 083 applies to the seeded rows.
	if _, err := store.writeDB.Exec("DELETE FROM schema_version"); err != nil {
		t.Fatalf("reset version: %v", err)
	}
	if _, err := store.writeDB.Exec("INSERT INTO schema_version (version) VALUES (82)"); err != nil {
		t.Fatalf("seed version: %v", err)
	}
	if err := store.runMigrations(); err != nil {
		t.Fatalf("runMigrations: %v", err)
	}

	semState := func(id string) (string, *string, float64) {
		t.Helper()
		var state string
		var reason *string
		var conf float64
		if err := store.writeDB.QueryRow(
			`SELECT memory_state, state_reason, confidence FROM semantic_memory WHERE id = ?`, id).
			Scan(&state, &reason, &conf); err != nil {
			t.Fatalf("read semantic %s: %v", id, err)
		}
		return state, reason, conf
	}
	epiState := func(id string) (string, *string, int) {
		t.Helper()
		var state string
		var reason *string
		var imp int
		if err := store.writeDB.QueryRow(
			`SELECT memory_state, state_reason, importance FROM episodic_memory WHERE id = ?`, id).
			Scan(&state, &reason, &imp); err != nil {
			t.Fatalf("read episodic %s: %v", id, err)
		}
		return state, reason, imp
	}

	// s-decay: re-activated, reason cleared, confidence lifted above the 0.15 prune floor.
	if st, reason, conf := semState("s-decay"); st != "active" {
		t.Errorf("s-decay must be re-activated, got state=%q", st)
	} else if reason != nil {
		t.Errorf("s-decay state_reason must be cleared, got %q", *reason)
	} else if conf < 0.30 {
		t.Errorf("s-decay confidence must be lifted to the reactivation floor (>=0.30), got %g", conf)
	}
	// e-decay: re-activated, importance lifted above the <=1 prune floor.
	if st, reason, imp := epiState("e-decay"); st != "active" {
		t.Errorf("e-decay must be re-activated, got state=%q", st)
	} else if reason != nil {
		t.Errorf("e-decay state_reason must be cleared, got %q", *reason)
	} else if imp < 2 {
		t.Errorf("e-decay importance must be lifted to the reactivation floor (>=2), got %d", imp)
	}

	// Correct losses stay pruned.
	for _, id := range []string{"s-superseded", "s-deduped"} {
		if st, _, _ := semState(id); st != "pruned" {
			t.Errorf("%s pruned for a real reason must NOT be re-activated, got state=%q", id, st)
		}
	}
	if st, _, _ := epiState("e-derivable"); st != "pruned" {
		t.Errorf("e-derivable pruned for a real reason must NOT be re-activated, got state=%q", st)
	}

	// Already-active memory is untouched (value signals not clamped to the floor).
	if st, _, conf := semState("s-active"); st != "active" || conf != 0.50 {
		t.Errorf("s-active must be untouched, got state=%q conf=%g", st, conf)
	}
	if st, _, imp := epiState("e-active"); st != "active" || imp != 5 {
		t.Errorf("e-active must be untouched, got state=%q imp=%d", st, imp)
	}
}
