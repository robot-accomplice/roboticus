package db

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// TestProactiveMemory_SurfacesSignalNotRawVolume proves the executive-entry
// branch (unresolved_question/plan/stopping_criteria) applies a recency window
// and importance floor instead of returning the raw top-N by importance. The
// production failure mode was 2829 stale unresolved_question rows surfacing every
// cadence tick; here a pile of stale/low-importance rows must be excluded while
// recent high-signal rows are kept.
func TestProactiveMemory_SurfacesSignalNotRawVolume(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s', 'default', 'test')`); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	// 30 stale-but-high-importance questions (older than the recency window) and
	// 3 recent-but-low-importance questions (below the floor) are noise. Two recent
	// high-signal rows are the only legitimate candidates.
	var b strings.Builder
	b.WriteString(`INSERT INTO working_memory (id, session_id, entry_type, content, importance, created_at) VALUES `)
	for i := 0; i < 30; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString("('stale-")
		b.WriteString(itoa(i))
		b.WriteString("','s','unresolved_question','stale q','10',datetime('now','-90 days'))")
	}
	if _, err := store.ExecContext(ctx, b.String()); err != nil {
		t.Fatalf("seed stale: %v", err)
	}
	if _, err := store.ExecContext(ctx, `
INSERT INTO working_memory (id, session_id, entry_type, content, importance, created_at) VALUES
  ('lowrecent-1','s','unresolved_question','recent low q', 1, datetime('now')),
  ('lowrecent-2','s','unresolved_question','recent low q2', 2, datetime('now')),
  ('signal-1','s','unresolved_question','recent high signal q', 9, datetime('now')),
  ('signal-2','s','plan','recent high signal plan', 8, datetime('now','-1 day'))`); err != nil {
		t.Fatalf("seed signal: %v", err)
	}

	rows, err := NewAgencyCandidateRepository(store).ProactiveMemory(ctx)
	if err != nil {
		t.Fatalf("ProactiveMemory: %v", err)
	}

	got := map[string]bool{}
	for _, r := range rows {
		got[r.ID] = true
	}
	if !got["signal-1"] || !got["signal-2"] {
		t.Fatalf("recent high-signal rows must be surfaced, got %v", got)
	}
	for id := range got {
		if strings.HasPrefix(id, "stale-") {
			t.Fatalf("stale row %q (outside recency window) must not be surfaced", id)
		}
		if strings.HasPrefix(id, "lowrecent-") {
			t.Fatalf("recent low-importance row %q (below floor) must not be surfaced", id)
		}
	}
}

// TestProactiveMemory_DoesNotResurfaceExhaustedOrParkedCandidate proves a
// question whose agency candidate already burned its executed-attempt budget, or
// that was parked, is not re-surfaced. Reuses the exact candidate-id and outcome
// accounting from the park gate / repairAgencyChurnArtifacts.
func TestProactiveMemory_DoesNotResurfaceExhaustedOrParkedCandidate(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s', 'default', 'test')`); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	if _, err := store.ExecContext(ctx, `
INSERT INTO working_memory (id, session_id, entry_type, content, importance, created_at) VALUES
  ('exhausted','s','unresolved_question','exhausted q', 9, datetime('now')),
  ('delegated-exhausted','s','unresolved_question','delegated smoke q', 9, datetime('now')),
  ('parked','s','unresolved_question','parked q', 9, datetime('now')),
  ('open','s','unresolved_question','still open q', 9, datetime('now'))`); err != nil {
		t.Fatalf("seed memory: %v", err)
	}

	// 'exhausted' burned the full attempt budget (mix of executed + execution_failed).
	insertDecision(t, store, "memory-diagnose-exhausted", "executed", 3)
	insertDecision(t, store, "memory-diagnose-exhausted", "execution_failed", core.DefaultAgencyMaxCandidateAttempts-3)
	// 'delegated-exhausted' burned the full attempt budget via delegated turns.
	insertDecision(t, store, "memory-diagnose-delegated-exhausted", "delegated", core.DefaultAgencyMaxCandidateAttempts)
	// 'parked' has a parked marker (still consulted by the gate).
	insertDecision(t, store, "memory-diagnose-parked", "parked", 1)

	rows, err := NewAgencyCandidateRepository(store).ProactiveMemory(ctx)
	if err != nil {
		t.Fatalf("ProactiveMemory: %v", err)
	}
	got := map[string]bool{}
	for _, r := range rows {
		got[r.ID] = true
	}
	if !got["open"] {
		t.Fatalf("still-open candidate must be surfaced, got %v", got)
	}
	if got["exhausted"] {
		t.Fatalf("exhausted candidate must not be re-surfaced")
	}
	if got["delegated-exhausted"] {
		t.Fatalf("delegated-exhausted candidate must not be re-surfaced")
	}
	if got["parked"] {
		t.Fatalf("parked candidate must not be re-surfaced")
	}
}

func TestProactiveMemory_ExcludesDeletedSessionRows(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('live-sess', 'default', 'test')`); err != nil {
		t.Fatalf("seed live session: %v", err)
	}
	if _, err := store.ExecContext(ctx, `
INSERT INTO working_memory (id, session_id, entry_type, content, importance, created_at) VALUES
  ('from-live','live-sess','unresolved_question','live question', 9, datetime('now')),
  ('from-deleted','deleted-sess','unresolved_question','deleted smoke question', 9, datetime('now')),
  ('from-global','','unresolved_question','global question', 9, datetime('now'))`); err != nil {
		t.Fatalf("seed working_memory: %v", err)
	}

	rows, err := NewAgencyCandidateRepository(store).ProactiveMemory(ctx)
	if err != nil {
		t.Fatalf("ProactiveMemory: %v", err)
	}
	got := map[string]bool{}
	for _, r := range rows {
		got[r.ID] = true
	}
	if !got["from-live"] {
		t.Fatalf("live-session row must be surfaced, got %v", got)
	}
	if !got["from-global"] {
		t.Fatalf("global (empty session_id) row must be surfaced, got %v", got)
	}
	if got["from-deleted"] {
		t.Fatalf("deleted-session row must not be surfaced as an agency candidate")
	}
}

// TestProactiveMemory_PlanHasNoCorrelatedSubquery guards the still-open accounting
// against regressing to a per-row correlated scan on the large, contended
// working_memory table (mirrors TestDedupToolFactAccretion_PlanHasNoCorrelatedSubquery).
func TestProactiveMemory_PlanHasNoCorrelatedSubquery(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	rows, err := store.QueryContext(ctx, "EXPLAIN QUERY PLAN "+proactiveMemorySQL,
		core.AgencyProactiveMemoryImportanceFloor, core.AgencyProactiveMemoryRecencyDays,
		core.DefaultAgencyMaxCandidateAttempts, core.AgencyMemoryCandidateLimit)
	if err != nil {
		t.Fatalf("explain query plan: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var plan strings.Builder
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
			t.Fatalf("scan plan row: %v", err)
		}
		plan.WriteString(detail)
		plan.WriteByte('\n')
	}
	if strings.Contains(plan.String(), "CORRELATED") {
		t.Fatalf("proactive-memory plan uses a correlated subquery (per-row scan):\n%s", plan.String())
	}
}

func insertDecision(t *testing.T, store *Store, candidateID, outcome string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if _, err := store.ExecContext(context.Background(), `
INSERT INTO agency_decisions (id, candidate_id, summary, scope, action_class, disposition, reason, outcome)
VALUES (?, ?, '', 'memory', 'diagnose', 'observe_only', '', ?)`,
			candidateID+"-"+outcome+"-"+itoa(i), candidateID, outcome); err != nil {
			t.Fatalf("insert decision: %v", err)
		}
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [20]byte
	pos := len(b)
	for i > 0 {
		pos--
		b[pos] = byte('0' + i%10)
		i /= 10
	}
	return string(b[pos:])
}
