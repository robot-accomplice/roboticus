package db

import (
	"testing"
)

// TestMigration072RetiresChatOnlyDelegations proves migration 072 retires legacy
// chat-only orchestration tasks (completed 'Delegated workflow' rows with no
// delivery proof) while sparing genuine delegations: pending work delegations, a
// completed delegation carrying a delivery proof, and a completed delegation with
// a descriptive (non-generic) title. Reproduces the upgraded-DB path by rewinding
// schema_version below 072 and re-running migrations.
func TestMigration072RetiresChatOnlyDelegations(t *testing.T) {
	store := testStore(t)

	seed := func(id, title, status, descr string) {
		t.Helper()
		if _, err := store.writeDB.Exec(
			`INSERT INTO tasks (id, title, description, status, priority, source)
			 VALUES (?, ?, ?, ?, 0, 'orchestrate-subagents')`,
			id, title, descr, status); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}

	// Chat-only violations (must be retired): completed, generic title, no proof.
	seed("chat-weather", "Delegated workflow", "completed", "Current conditions in Geneva: sunny, 22C.")
	seed("chat-bio", "Delegated workflow", "completed", "Jon is a developer in Geneva.")
	// Spared: pending work delegation (result not yet produced).
	seed("pending-deploy", "Delegated workflow", "pending", "Deploy payments-api to staging.")
	// Spared: completed but carries a work-output delivery proof.
	seed("work-proof", "Delegated workflow", "completed", "Wrote the config.\n\n✓ delivered via write_file: tmp/cfg.json")
	// Spared: completed with a descriptive (non-generic) workflow title.
	seed("named-work", "Evidence sweep", "completed", "Compiled the audit report.")
	// Spared: a non-delegation task that happens to be completed.
	if _, err := store.writeDB.Exec(
		`INSERT INTO tasks (id, title, description, status, priority, source)
		 VALUES ('cron-task', 'Delegated workflow', 'x', 'completed', 0, 'cron')`); err != nil {
		t.Fatalf("seed cron-task: %v", err)
	}

	// Rewind below 072 and re-run migrations so 072 applies to the seeded rows.
	if _, err := store.writeDB.Exec("DELETE FROM schema_version"); err != nil {
		t.Fatalf("reset version: %v", err)
	}
	if _, err := store.writeDB.Exec("INSERT INTO schema_version (version) VALUES (71)"); err != nil {
		t.Fatalf("seed version: %v", err)
	}
	if err := store.runMigrations(); err != nil {
		t.Fatalf("runMigrations: %v", err)
	}

	exists := func(id string) bool {
		var n int
		if err := store.writeDB.QueryRow(`SELECT COUNT(*) FROM tasks WHERE id = ?`, id).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", id, err)
		}
		return n > 0
	}

	for _, id := range []string{"chat-weather", "chat-bio"} {
		if exists(id) {
			t.Errorf("chat-only delegation %s should have been retired", id)
		}
	}
	for _, id := range []string{"pending-deploy", "work-proof", "named-work", "cron-task"} {
		if !exists(id) {
			t.Errorf("legit task %s must NOT be retired", id)
		}
	}
}
