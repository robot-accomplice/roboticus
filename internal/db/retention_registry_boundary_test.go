package db

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/core"
)

// TestRetention_PaidServiceRequestSurvivesTheOperationalSweep pins WHICH CLOCK owns the one
// table that records a payment RECEIVED.
//
// WHY THIS MATTERS, not just what it does: service_requests carries payment_tx_hash,
// paid_amount and payment_verified_at, and nothing else in the schema does --
// RevenueAccountingRepository.RecordTransaction, the only writer of the `transactions` table
// that looks like the books, has no production caller. So a row deleted here is a sale with no
// surviving evidence that money changed hands, and no second copy to rebuild it from. The table
// was classified as aged telemetry and swept by a bare `created_at < cutoff` on the 30-day
// mechanic quarantine window with no status predicate, unattended, on a daily heartbeat: a
// customer who paid on day 1 and was still awaiting fulfilment on day 31 lost both the
// obligation and the proof of payment.
//
// The test therefore asserts the classification, not the SQL: a PAID, UNFULFILLED request
// older than every operational window must survive a full hygiene pass, and one older than the
// financial window must not -- because "keep the books" and "keep forever" are different
// promises, and the second one is how state.db bloats.
func TestRetention_PaidServiceRequestSurvivesTheOperationalSweep(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	ins := func(id, createdAt string) {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO service_requests
			   (id, service_id, requester, parameters_json, status, quoted_amount, currency,
			    recipient, quote_expires_at, payment_tx_hash, paid_amount, payment_verified_at, created_at)
			 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, "svc-1", "customer-1", "{}", "payment_verified", 42.0, "USDC",
			"0xrecipient", createdAt, "0xpaidtxhash", 42.0, createdAt, createdAt); err != nil {
			t.Fatal(err)
		}
	}
	// Past every operational window (quarantine is 30 days), far inside the financial one.
	agedPastOperational := now.AddDate(0, 0, -(core.DefaultMechanicQuarantineRetentionDays + 400)).Format(dbTimeLayout)
	// Past the financial window too: the books are bounded, not kept forever.
	agedPastFinancial := now.AddDate(0, 0, -(core.DefaultFinancialRetentionDays + 400)).Format(dbTimeLayout)
	ins("sr-paid-past-operational", agedPastOperational)
	ins("sr-paid-past-financial", agedPastFinancial)

	if _, err := store.RunHygiene(ctx, RetentionPolicy{
		QuarantineDays:        core.DefaultMechanicQuarantineRetentionDays,
		SessionDays:           core.DefaultSessionRetentionDays,
		FinancialDays:         core.DefaultFinancialRetentionDays,
		AuditDays:             core.DefaultAuditRetentionDays,
		SecurityDays:          core.DefaultSecurityRetentionDays,
		ScratchpadArchiveDays: core.DefaultScratchpadArchiveRetentionDays,
	}, now); err != nil {
		t.Fatalf("hygiene: %v", err)
	}

	assertExactSurvivors(t, store, ctx, "service_requests",
		[]string{"sr-paid-past-operational"},
		[]string{"sr-paid-past-financial"})
}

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
	before, at, after := straddle(now, core.DefaultMemoryStaleDays)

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

	removed, err := store.repairAgedStaleMemory(ctx, core.DefaultMemoryRetention(), now)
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
