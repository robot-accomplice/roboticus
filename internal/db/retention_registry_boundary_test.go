package db

import (
	"context"
	"testing"
	"time"
)

// retention_registry_boundary_test.go pins the EXACT age boundary of every
// single-predicate age-DELETE that was migrated onto pruneByRetentionRule
// (repairAgedTurnDiagnostics, repairAgedStaleMemory, repairAgedModelSelectionEvents,
// repairStaleDeadTasks). This is DATA-DELETION code: a wrong window or a flipped
// comparison operator deletes user rows that the original bespoke func kept (or
// keeps rows it deleted). The registry executor deletes `CutoffColumn < cutoff`
// where cutoff = now.AddDate(0,0,-effectiveDays) — exactly the formula and the
// strict `<` operator the pre-migration bespoke funcs used (verified against the
// pre-76a62310 source). These tests seed rows straddling that precise cutoff
// timestamp (one tick before = deleted, exactly AT = kept because `<` is strict,
// one tick after = kept) so any drift in the window or the operator fails RED.

const dbTimeLayout = "2006-01-02 15:04:05"

// straddle returns three timestamps around the cutoff: one second before (must be
// deleted), the cutoff itself (must be KEPT — the comparison is strict `<`), and
// one second after (must be kept).
func straddle(now time.Time, retentionDays int) (before, at, after string) {
	cut := now.AddDate(0, 0, -retentionDays).UTC()
	return cut.Add(-time.Second).Format(dbTimeLayout),
		cut.Format(dbTimeLayout),
		cut.Add(time.Second).Format(dbTimeLayout)
}

// TestRetentionBoundary_AgedTurnDiagnostics pins repairAgedTurnDiagnostics to the
// exact created_at < (now - retentionDays) boundary on turn_diagnostic_events.
func TestRetentionBoundary_AgedTurnDiagnostics(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	const retentionDays = 30 // > turnDiagnosticRetentionMinDays floor, so the floor does not move the cutoff
	before, at, after := straddle(now, retentionDays)

	exec := func(q string, args ...any) {
		if _, err := store.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	tde := func(id, ts string, seq int) {
		exec(`INSERT INTO turn_diagnostic_events (id, turn_id, seq, event_type, created_at) VALUES (?,?,?,?,?)`,
			id, "t1", seq, "stage", ts)
	}
	tde("tde-before", before, 1)
	tde("tde-at", at, 2)
	tde("tde-after", after, 3)

	removed, err := store.repairAgedTurnDiagnostics(ctx, retentionDays, now)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1 (only the row strictly before the cutoff)", removed)
	}
	assertExactSurvivors(t, store, ctx, "turn_diagnostic_events", []string{"tde-at", "tde-after"}, []string{"tde-before"})
}

// TestRetentionBoundary_AgedStaleMemory pins repairAgedStaleMemory to the exact
// demoted_at boundary AND its ExtraWhere (memory_state='stale') on both tables.
// The cutoff is measured from DEMOTION, not creation: the window exists to make a demotion
// reversible, so cutting on created_at made it zero days wide (see migration 099).
func TestRetentionBoundary_AgedStaleMemory(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	before, at, after := straddle(now, staleMemoryRetentionDays)

	exec := func(q string, args ...any) {
		if _, err := store.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	// stale tier: straddle the cutoff.
	exec(`INSERT INTO episodic_memory (id, classification, content, memory_state, created_at, demoted_at) VALUES (?,?,?,?,?,?)`, "ep-before", "x", "c", "stale", before, before)
	exec(`INSERT INTO episodic_memory (id, classification, content, memory_state, created_at, demoted_at) VALUES (?,?,?,?,?,?)`, "ep-at", "x", "c", "stale", at, at)
	exec(`INSERT INTO episodic_memory (id, classification, content, memory_state, created_at, demoted_at) VALUES (?,?,?,?,?,?)`, "ep-after", "x", "c", "stale", after, after)
	// active row strictly before the cutoff must survive — the ExtraWhere gates the prune to the stale tier.
	exec(`INSERT INTO episodic_memory (id, classification, content, memory_state, created_at, demoted_at) VALUES (?,?,?,?,?,?)`, "ep-active", "x", "c", "active", before, nil)
	exec(`INSERT INTO semantic_memory (id, category, key, value, memory_state, created_at, demoted_at) VALUES (?,?,?,?,?,?,?)`, "sm-before", "c", "k", "v", "stale", before, before)

	removed, err := store.repairAgedStaleMemory(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 2 {
		t.Fatalf("removed = %d, want 2 (ep-before + sm-before)", removed)
	}
	assertExactSurvivors(t, store, ctx, "episodic_memory",
		[]string{"ep-at", "ep-after", "ep-active"}, []string{"ep-before"})
	assertExactSurvivors(t, store, ctx, "semantic_memory", nil, []string{"sm-before"})
}

// TestRetentionBoundary_AgedModelSelectionEvents pins repairAgedModelSelectionEvents
// to the exact created_at boundary on model_selection_events.
func TestRetentionBoundary_AgedModelSelectionEvents(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	const retentionDays = 30 // > turnDiagnosticRetentionMinDays floor
	before, at, after := straddle(now, retentionDays)

	exec := func(q string, args ...any) {
		if _, err := store.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	mse := func(id, ts string) {
		exec(`INSERT INTO model_selection_events
			(id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model, user_excerpt, candidates_json, created_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			id, "t1", "s1", "a1", "cli", "m", "auto", "m", "x", "[]", ts)
	}
	mse("mse-before", before)
	mse("mse-at", at)
	mse("mse-after", after)

	removed, err := store.repairAgedModelSelectionEvents(ctx, retentionDays, now)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1 (only the row strictly before the cutoff)", removed)
	}
	assertExactSurvivors(t, store, ctx, "model_selection_events", []string{"mse-at", "mse-after"}, []string{"mse-before"})
}

// TestRetentionBoundary_StaleDeadTasks pins repairStaleDeadTasks to the exact
// created_at boundary AND its ExtraWhere (source + status='pending').
func TestRetentionBoundary_StaleDeadTasks(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	before, at, after := straddle(now, staleDeadTaskRetentionDays)

	exec := func(id, status, src, ts string) {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO tasks (id, title, status, source, created_at, updated_at) VALUES (?,?,?,?,?,?)`,
			id, id, status, src, ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	exec("task-before", "pending", staleDeadTaskSource, before)
	exec("task-at", "pending", staleDeadTaskSource, at)
	exec("task-after", "pending", staleDeadTaskSource, after)
	// strictly-before but non-pending / wrong source must survive — the ExtraWhere scopes the prune.
	exec("task-before-done", "completed", staleDeadTaskSource, before)
	exec("task-before-othersrc", "pending", "cron", before)

	removed, err := store.repairStaleDeadTasks(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1 (only the pending orchestration task strictly before the cutoff)", removed)
	}
	assertExactSurvivors(t, store, ctx, "tasks",
		[]string{"task-at", "task-after", "task-before-done", "task-before-othersrc"},
		[]string{"task-before"})
}

// assertExactSurvivors asserts each id in survive still exists and each id in gone
// was deleted, so a boundary regression that deletes a kept row (data loss) or
// keeps a deleted row fails the test by name.
func assertExactSurvivors(t *testing.T, store *Store, ctx context.Context, table string, survive, gone []string) {
	t.Helper()
	count := func(id string) int {
		var n int
		if err := store.QueryRowContext(ctx, `SELECT count(*) FROM `+table+` WHERE id = ?`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, id := range survive {
		if count(id) != 1 {
			t.Errorf("%s.%s was wrongly DELETED (boundary regression: data loss)", table, id)
		}
	}
	for _, id := range gone {
		if count(id) != 0 {
			t.Errorf("%s.%s was NOT deleted (boundary regression: under-prune)", table, id)
		}
	}
}
