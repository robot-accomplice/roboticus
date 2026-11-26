package db

import (
	"context"
	"testing"
	"time"
)

// ── Recurring source 1: session-deletion referential integrity ───────────────
//
// DeleteSession must remove EVERY dependent row, and RunHygiene must heal any
// instance that already accreted orphans (dependents whose session_id no longer
// resolves to a parent session). Production evidence: tables added after the
// original cascade (session_model_performance with a sessions FK, plus
// turn_diagnostics / model_selection_events / working_memory / approval_requests
// keyed by session_id, turn_diagnostic_events keyed by turn_id, and embeddings of
// deleted session_messages) were not deleted with the session.

// TestDeleteSession_RemovesAllSessionScopedDependents guards the source fix: a
// DeleteSession over a session that owns rows in every session-scoped table must
// leave no orphan behind (and must not fail the sessions(id) FK).
func TestDeleteSession_RemovesAllSessionScopedDependents(t *testing.T) {
	store := openTestStore(t)
	repo := NewSessionRepository(store)
	ctx := context.Background()

	id := NewID()
	if err := repo.CreateSession(ctx, id, "agent1", "api"); err != nil {
		t.Fatal(err)
	}
	turnID := NewID()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id, created_at) VALUES (?, ?, datetime('now'))`, turnID, id); err != nil {
		t.Fatal(err)
	}
	msgID := NewID()
	if err := repo.StoreMessage(ctx, msgID, id, "user", "hello"); err != nil {
		t.Fatal(err)
	}

	// Seed one row in each session-scoped dependent that the original cascade
	// did NOT delete. These are the orphan classes the source fix must close.
	seeds := []struct {
		label string
		sql   string
		args  []any
	}{
		// FK to sessions(id): a present row makes DELETE FROM sessions FAIL when
		// foreign_keys=ON unless the cascade deletes it first.
		{"session_model_performance",
			`INSERT INTO session_model_performance (id, session_id, model, turn_count) VALUES (?, ?, 'm', 1)`,
			[]any{NewID(), id}},
		// session_id-keyed, no FK — silently orphaned.
		{"turn_diagnostics",
			`INSERT INTO turn_diagnostics (id, turn_id, session_id) VALUES (?, ?, ?)`,
			[]any{NewID(), turnID, id}},
		{"model_selection_events",
			`INSERT INTO model_selection_events (id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model, user_excerpt, candidates_json)
			 VALUES (?, ?, ?, 'a', 'api', 'm', 's', 'm', 'x', '[]')`,
			[]any{NewID(), turnID, id}},
		{"approval_requests",
			`INSERT INTO approval_requests (id, tool_name, tool_input, session_id, turn_id, timeout_at) VALUES (?, 'noop', '{}', ?, ?, CAST(unixepoch('subsec') * 1000 AS INTEGER))`,
			[]any{NewID(), id, turnID}},
		// turn_id-keyed event trail — orphaned when its turn is deleted.
		{"turn_diagnostic_events",
			`INSERT INTO turn_diagnostic_events (id, turn_id, seq, event_type) VALUES (?, ?, 1, 'evt')`,
			[]any{NewID(), turnID}},
		// embeddings keyed by (source_table, source_id) over a session_message.
		{"embeddings",
			`INSERT INTO embeddings (id, source_table, source_id, content_preview) VALUES (?, 'session_messages', ?, 'hi')`,
			[]any{NewID(), msgID}},
	}
	for _, s := range seeds {
		if _, err := store.ExecContext(ctx, s.sql, s.args...); err != nil {
			t.Fatalf("seed %s: %v", s.label, err)
		}
	}

	// working_memory is provenance-keyed agent executive state that must SURVIVE
	// session deletion (its lifecycle is owned by the agency-churn pass).
	if _, err := store.ExecContext(ctx,
		`INSERT INTO working_memory (id, session_id, entry_type, content) VALUES (?, ?, 'unresolved_question', 'survives')`,
		NewID(), id); err != nil {
		t.Fatalf("seed working_memory: %v", err)
	}

	if err := repo.DeleteSession(ctx, id); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}

	var wm int
	if err := store.QueryRowContext(ctx, `SELECT count(*) FROM working_memory WHERE session_id = ?`, id).Scan(&wm); err != nil {
		t.Fatal(err)
	}
	if wm != 1 {
		t.Errorf("working_memory must survive session deletion: %d rows remain (want 1)", wm)
	}

	checks := []struct {
		label string
		sql   string
		arg   any
	}{
		{"session_model_performance", `SELECT count(*) FROM session_model_performance WHERE session_id = ?`, id},
		{"turn_diagnostics", `SELECT count(*) FROM turn_diagnostics WHERE session_id = ?`, id},
		{"model_selection_events", `SELECT count(*) FROM model_selection_events WHERE session_id = ?`, id},
		{"approval_requests", `SELECT count(*) FROM approval_requests WHERE session_id = ?`, id},
		{"turn_diagnostic_events", `SELECT count(*) FROM turn_diagnostic_events WHERE turn_id = ?`, turnID},
		{"embeddings", `SELECT count(*) FROM embeddings WHERE source_table = 'session_messages' AND source_id = ?`, msgID},
	}
	for _, c := range checks {
		var n int
		if err := store.QueryRowContext(ctx, c.sql, c.arg).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", c.label, err)
		}
		if n != 0 {
			t.Errorf("%s not cascade-deleted: %d rows remain", c.label, n)
		}
	}
}

// TestRunHygiene_RepairOrphanedSessionRows guards the cleanup pass: rows whose
// session_id has no parent session are removed; rows under a live session stay.
func TestRunHygiene_RepairOrphanedSessionRows(t *testing.T) {
	store := openTestStore(t)
	repo := NewSessionRepository(store)
	ctx := context.Background()

	// A live session whose rows must SURVIVE the orphan sweep.
	live := NewID()
	if err := repo.CreateSession(ctx, live, "agent1", "api"); err != nil {
		t.Fatal(err)
	}
	liveTurn := NewID()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id, created_at) VALUES (?, ?, datetime('now'))`, liveTurn, live); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turn_diagnostics (id, turn_id, session_id) VALUES (?, ?, ?)`, NewID(), liveTurn, live); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO working_memory (id, session_id, entry_type, content) VALUES (?, ?, 'note', 'keep')`, NewID(), live); err != nil {
		t.Fatal(err)
	}

	// Orphans: dependents whose session_id points at a session that does not exist.
	ghost := "ghost-session-does-not-exist"
	orphanInserts := []struct {
		label string
		sql   string
	}{
		{"turn_diagnostics", `INSERT INTO turn_diagnostics (id, turn_id, session_id) VALUES (?, 'ghost-turn', ?)`},
		{"model_selection_events", `INSERT INTO model_selection_events (id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model, user_excerpt, candidates_json) VALUES (?, 'ghost-turn', ?, 'a', 'api', 'm', 's', 'm', 'x', '[]')`},
		{"approval_requests", `INSERT INTO approval_requests (id, tool_name, tool_input, session_id, turn_id, timeout_at) VALUES (?, 'noop', '{}', ?, 'ghost-turn', CAST(unixepoch('subsec') * 1000 AS INTEGER))`},
	}
	for _, o := range orphanInserts {
		if _, err := store.ExecContext(ctx, o.sql, NewID(), ghost); err != nil {
			t.Fatalf("seed orphan %s: %v", o.label, err)
		}
	}

	// working_memory with a dead session_id must NOT be swept: executive state
	// outlives its session (owned by the agency-churn pass, not the orphan sweep).
	if _, err := store.ExecContext(ctx,
		`INSERT INTO working_memory (id, session_id, entry_type, content) VALUES (?, ?, 'unresolved_question', 'keep-orphan')`,
		NewID(), ghost); err != nil {
		t.Fatalf("seed working_memory orphan: %v", err)
	}

	report, err := store.RunHygiene(ctx, RetentionPolicy{QuarantineDays: 30}, time.Now())
	if err != nil {
		t.Fatalf("RunHygiene: %v", err)
	}
	if report.OrphanedSessionRowsRemoved < int64(len(orphanInserts)) {
		t.Fatalf("OrphanedSessionRowsRemoved = %d, want >= %d", report.OrphanedSessionRowsRemoved, len(orphanInserts))
	}

	// Orphans gone.
	for _, tbl := range []string{"turn_diagnostics", "model_selection_events", "approval_requests"} {
		var n int
		if err := store.QueryRowContext(ctx, `SELECT count(*) FROM `+tbl+` WHERE session_id = ?`, ghost).Scan(&n); err != nil {
			t.Fatalf("count orphan %s: %v", tbl, err)
		}
		if n != 0 {
			t.Errorf("orphan %s not removed: %d remain", tbl, n)
		}
	}
	// working_memory with a dead session_id must be preserved (not session-owned).
	var wmOrphan int
	if err := store.QueryRowContext(ctx, `SELECT count(*) FROM working_memory WHERE session_id = ?`, ghost).Scan(&wmOrphan); err != nil {
		t.Fatal(err)
	}
	if wmOrphan != 1 {
		t.Errorf("working_memory orphan was wrongly swept: %d remain (want 1)", wmOrphan)
	}
	// Live session rows preserved.
	for _, tbl := range []string{"turn_diagnostics", "working_memory"} {
		var n int
		if err := store.QueryRowContext(ctx, `SELECT count(*) FROM `+tbl+` WHERE session_id = ?`, live).Scan(&n); err != nil {
			t.Fatalf("count live %s: %v", tbl, err)
		}
		if n != 1 {
			t.Errorf("live %s row was wrongly removed: %d remain (want 1)", tbl, n)
		}
	}
}

// ── Recurring source 2: task idempotency / lifecycle ─────────────────────────

// TestCreateWorkflow_IsIdempotentForOpenTask guards the source fix: a retrying
// creator must NOT accrete duplicate pending tasks for the same logical work
// (the 125-duplicate "Delegated workflow" accretion). A second create of the same
// (name, description, source) while the prior task is still open returns the
// existing task instead of inserting a new row.
func TestCreateWorkflow_IsIdempotentForOpenTask(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	seedEnabledSubagent(t, store)

	spec := OrchestrationPlanSpec{
		WorkflowName: "workspace-cleanup",
		Pattern:      OrchestrationPatternSequential,
		Subtasks:     []OrchestrationSubtaskSpec{{Description: "tidy the workspace"}},
	}

	repo := NewSubagentOrchestrationRepository(store)
	first, err := repo.CreateWorkflow(ctx, spec)
	if err != nil {
		t.Fatalf("first CreateWorkflow: %v", err)
	}
	// Simulate the retry/failure loop: many more creates of the SAME work.
	for i := 0; i < 124; i++ {
		if _, err := repo.CreateWorkflow(ctx, spec); err != nil {
			t.Fatalf("retry CreateWorkflow %d: %v", i, err)
		}
	}

	var pending int
	if err := store.QueryRowContext(ctx,
		`SELECT count(*) FROM tasks WHERE source = 'orchestrate-subagents' AND status = 'pending'`).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 1 {
		t.Fatalf("duplicate pending tasks accreted: got %d, want 1", pending)
	}
	// The retries must reuse the original task id, not mint new ones.
	var sameID string
	if err := store.QueryRowContext(ctx,
		`SELECT id FROM tasks WHERE source = 'orchestrate-subagents' AND status = 'pending'`).Scan(&sameID); err != nil {
		t.Fatal(err)
	}
	if sameID != first.WorkflowID {
		t.Fatalf("idempotent create returned a different id: got %s, want %s", sameID, first.WorkflowID)
	}
}

// TestRunHygiene_RepairStaleDeadTasks guards the cleanup pass: abandoned pending
// orchestration tasks older than the retention bound are removed; live (recent)
// pending tasks and terminal tasks are kept.
func TestRunHygiene_RepairStaleDeadTasks(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	old := time.Now().AddDate(0, 0, -(staleDeadTaskRetentionDays + 5)).UTC().Format("2006-01-02 15:04:05")
	recent := time.Now().UTC().Format("2006-01-02 15:04:05")

	rows := []struct {
		id, status, src, ts string
	}{
		{"stale-1", "pending", "orchestrate-subagents", old},     // remove
		{"stale-2", "pending", "orchestrate-subagents", old},     // remove
		{"recent-1", "pending", "orchestrate-subagents", recent}, // keep (live)
		{"done-old", "completed", "orchestrate-subagents", old},  // keep (terminal)
	}
	for _, r := range rows {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO tasks (id, title, status, source, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			r.id, r.id, r.status, r.src, r.ts, r.ts); err != nil {
			t.Fatalf("seed %s: %v", r.id, err)
		}
	}

	report, err := store.RunHygiene(ctx, RetentionPolicy{QuarantineDays: 30}, time.Now())
	if err != nil {
		t.Fatalf("RunHygiene: %v", err)
	}
	if report.StaleDeadTasksRemoved != 2 {
		t.Fatalf("StaleDeadTasksRemoved = %d, want 2", report.StaleDeadTasksRemoved)
	}
	for _, keep := range []string{"recent-1", "done-old"} {
		var n int
		if err := store.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE id = ?`, keep).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("task %s was wrongly removed", keep)
		}
	}
	for _, gone := range []string{"stale-1", "stale-2"} {
		var n int
		if err := store.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE id = ?`, gone).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("stale task %s was not removed", gone)
		}
	}
}

// TestRunHygiene_AgedPipelineAndModelTraces pins the age cap on the sibling
// per-turn diagnostic tables (pipeline_traces + its react_traces children, and
// model_selection_events) that — like turn_diagnostic_events before its fix —
// were pruned ONLY on session-cascade delete and so grew unbounded on long-lived
// sessions (the same class that drove the 2026-06-26 startup-stall outage). It
// asserts prune-old / keep-recent and, crucially, FK-ordered deletion: a
// react_traces row whose OWN created_at is recent is still pruned because its
// parent pipeline_trace is aged, so the child cannot orphan or trip the enforced
// pipeline_traces(id) foreign key.
func TestRunHygiene_AgedPipelineAndModelTraces(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	ts := func(age time.Duration) string { return now.Add(-age).Format("2006-01-02 15:04:05") }
	old := 60 * 24 * time.Hour // past the 30-day window
	recent := 1 * 24 * time.Hour

	// pipeline_traces: one aged (pruned), one recent (kept).
	if _, err := store.ExecContext(ctx,
		`INSERT INTO pipeline_traces (id, turn_id, created_at) VALUES ('pt-old', 'turn-old', ?)`, ts(old)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO pipeline_traces (id, turn_id, created_at) VALUES ('pt-recent', 'turn-recent', ?)`, ts(recent)); err != nil {
		t.Fatal(err)
	}
	// react_traces children. The child of the AGED parent is itself RECENT: it must
	// still be pruned (keyed on parent age), proving FK-ordered deletion.
	if _, err := store.ExecContext(ctx,
		`INSERT INTO react_traces (id, pipeline_trace_id, created_at) VALUES ('rt-of-old', 'pt-old', ?)`, ts(recent)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO react_traces (id, pipeline_trace_id, created_at) VALUES ('rt-of-recent', 'pt-recent', ?)`, ts(recent)); err != nil {
		t.Fatal(err)
	}
	// model_selection_events: one aged (pruned), one recent (kept). session_id is the
	// empty sentinel so the earlier repairOrphanedSessionRows pass (which sweeps this
	// table by dead session_id but excludes '') leaves these rows for the age pass.
	insMSE := func(id, when string) {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO model_selection_events (id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model, user_excerpt, candidates_json, created_at)
			 VALUES (?, 'turn', '', 'a', 'api', 'm', 's', 'm', 'x', '[]', ?)`, id, when); err != nil {
			t.Fatal(err)
		}
	}
	insMSE("mse-old", ts(old))
	insMSE("mse-recent", ts(recent))

	count := func(table, id string) int {
		var n int
		_ = store.QueryRowContext(ctx, `SELECT count(*) FROM `+table+` WHERE id = ?`, id).Scan(&n)
		return n
	}

	report, err := store.RunHygiene(ctx, RetentionPolicy{QuarantineDays: 30}, now)
	if err != nil {
		t.Fatalf("RunHygiene: %v", err)
	}

	// Report wiring.
	if report.AgedPipelineTracesRemoved != 1 {
		t.Errorf("AgedPipelineTracesRemoved = %d, want 1", report.AgedPipelineTracesRemoved)
	}
	if report.AgedReactTracesRemoved != 1 {
		t.Errorf("AgedReactTracesRemoved = %d, want 1", report.AgedReactTracesRemoved)
	}
	if report.AgedModelSelectionEventsRemoved != 1 {
		t.Errorf("AgedModelSelectionEventsRemoved = %d, want 1", report.AgedModelSelectionEventsRemoved)
	}

	// Aged rows pruned; recent rows kept.
	if count("pipeline_traces", "pt-old") != 0 {
		t.Error("aged pipeline_trace must be pruned")
	}
	if count("pipeline_traces", "pt-recent") != 1 {
		t.Error("recent pipeline_trace must be kept")
	}
	if count("react_traces", "rt-of-old") != 0 {
		t.Error("react_trace of an aged pipeline_trace must be pruned (FK-ordered), even though its own created_at is recent")
	}
	if count("react_traces", "rt-of-recent") != 1 {
		t.Error("react_trace of a recent pipeline_trace must be kept")
	}
	if count("model_selection_events", "mse-old") != 0 {
		t.Error("aged model_selection_event must be pruned")
	}
	if count("model_selection_events", "mse-recent") != 1 {
		t.Error("recent model_selection_event must be kept")
	}

	// Floor: a sub-floor retention (0) clamps to the 7-day floor rather than wiping
	// the whole trail, so a 5-day-old row survives. Asserted on both tables.
	if _, err := store.ExecContext(ctx,
		`INSERT INTO pipeline_traces (id, turn_id, created_at) VALUES ('pt-5d', 'turn-5d', ?)`, ts(5*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	insMSE("mse-5d", ts(5*24*time.Hour))
	if _, _, err := store.repairAgedPipelineTraces(ctx, 0, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.repairAgedModelSelectionEvents(ctx, 0, now); err != nil {
		t.Fatal(err)
	}
	if count("pipeline_traces", "pt-5d") != 1 {
		t.Error("sub-floor retention must clamp to the 7-day floor, keeping a 5-day-old pipeline_trace")
	}
	if count("model_selection_events", "mse-5d") != 1 {
		t.Error("sub-floor retention must clamp to the 7-day floor, keeping a 5-day-old model_selection_event")
	}
}

func seedEnabledSubagent(t *testing.T, store *Store) {
	t.Helper()
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sub_agents (id, name, description, enabled, role) VALUES (?, 'worker', 'general worker', 1, 'subagent')`,
		NewID()); err != nil {
		t.Fatalf("seed sub_agent: %v", err)
	}
}

// TestRunHygiene_AgedTurnDiagnostics pins the age cap on the per-turn diagnostic
// trail that closes the unbounded-growth defect behind the 2026-06-26 startup-
// stall outage: events past the retention window are pruned, recent events are
// kept, and a misconfigured sub-floor retention clamps to the 7-day floor rather
// than wiping the whole RCA trail.
func TestRunHygiene_AgedTurnDiagnostics(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	insert := func(id string, age time.Duration) {
		ts := now.Add(-age).Format("2006-01-02 15:04:05")
		if _, err := store.ExecContext(ctx,
			`INSERT INTO turn_diagnostic_events (id, turn_id, seq, event_type, created_at) VALUES (?, ?, 1, 'evt', ?)`,
			id, "turn-"+id, ts); err != nil {
			t.Fatal(err)
		}
	}
	count := func(id string) int {
		var n int
		_ = store.QueryRowContext(ctx, `SELECT count(*) FROM turn_diagnostic_events WHERE id = ?`, id).Scan(&n)
		return n
	}

	insert("old", 60*24*time.Hour)   // 60 days — past the 30-day window
	insert("recent", 1*24*time.Hour) // 1 day — within the window

	removed, err := store.repairAgedTurnDiagnostics(ctx, 30, now)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Fatalf("expected 1 aged row pruned, got %d", removed)
	}
	if count("old") != 0 {
		t.Error("aged diagnostic event must be pruned")
	}
	if count("recent") != 1 {
		t.Error("recent diagnostic event must be kept")
	}

	// Floor: a sub-floor retention (0) clamps to 7 days, so a 5-day-old row
	// survives instead of the entire RCA trail being wiped.
	insert("five-day", 5*24*time.Hour)
	if _, err := store.repairAgedTurnDiagnostics(ctx, 0, now); err != nil {
		t.Fatal(err)
	}
	if count("five-day") != 1 {
		t.Error("sub-floor retention must clamp to the 7-day floor, keeping a 5-day-old row")
	}
}
