package modelbench

// Code organization: test file split by responsibility (~500-line cap).

import (
	"context"
	"encoding/json"
	"testing"

	"roboticus/internal/agent"
	"roboticus/internal/db"
)

// Phase timings must survive the read path against the REAL migrated schema.
//
// The defect this encodes: GetTurnDiagnostics selects 29 columns.
// ExercisePhaseTimingsFromStore passed 26 Scan destinations, because three
// columns (request_tool_schema_tokens, request_assembled_tokens,
// request_tool_schemas_json) were added to the query and the caller was never
// updated. Scan failed on every call, the error was swallowed, and
// phase_timings_json was empty on 100 percent of benchmark rows.
//
// The consequence was not a missing column. With phase timings absent, the
// latency attribution falls back to whole-pipeline wall time, so every reported
// "model latency" included all harness overhead. Model selection decisions were
// taken from that number.
//
// A fake row source would have passed while production failed. The store is
// real so the migrations define the columns the query selects.
func TestExercisePhaseTimingsFromStore_ReadsTheRealSchema(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/timings.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	const sid, tid = "sess-timings", "turn-timings"
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES (?, 'a', 'benchmark', 'active', datetime('now'), datetime('now'))`, sid); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id, created_at) VALUES (?, ?, datetime('now'))`, tid, sid); err != nil {
		t.Fatalf("seed turn: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turn_diagnostics
		   (id, turn_id, session_id, channel, status, final_model, final_provider,
		    total_ms, inference_attempts, fallback_count, tool_call_count,
		    guard_retry_count)
		 VALUES ('td-1', ?, ?, 'benchmark', 'ok', 'qwen2.5-7b-instruct', 'local-qwen',
		         4210, 1, 0, 2, 0)`, tid, sid); err != nil {
		t.Fatalf("seed turn diagnostics: %v", err)
	}

	timings := ExercisePhaseTimingsFromStore(ctx, store, tid)
	if timings == nil {
		t.Fatal("phase timings are nil: the read path failed and the error was swallowed")
	}
	if timings.TotalMs != 4210 {
		t.Fatalf("total_ms = %d, want 4210", timings.TotalMs)
	}
	if timings.ToolCallCount != 2 {
		t.Fatalf("tool_call_count = %d, want 2", timings.ToolCallCount)
	}
}

// The exercise row must carry the context window the turn was ACTUALLY budgeted against (KOP-408).
//
// Without it, two models scored on input budgets 32x apart were indistinguishable in the stored
// rows: a model starved by an unknown-window 8k fallback looked like a model that could not do
// the task. The applied window is the one the turn recorded in its context_budget_resolved event
// (the sidecar's real --ctx-size beats the name table), so that event is the source, not a fresh
// table lookup here, which would silently disagree with what the turn used.
func TestExercisePhaseTimingsFromStore_CarriesTheAppliedContextWindow(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/window.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	const sid, tid = "sess-window", "turn-window"
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES (?, 'a', 'benchmark', 'active', datetime('now'), datetime('now'))`, sid); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id, created_at) VALUES (?, ?, datetime('now'))`, tid, sid); err != nil {
		t.Fatalf("seed turn: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turn_diagnostics (id, turn_id, session_id, channel, status, total_ms)
		 VALUES ('td-w', ?, ?, 'benchmark', 'ok', 900)`, tid, sid); err != nil {
		t.Fatalf("seed turn diagnostics: %v", err)
	}
	// The sidecar window differs from the name table's 262144 for qwen3, so a table lookup in
	// place of the recorded event fails this test. Serialize through the producer's own typed
	// payload (DetailsMap) so producer and consumer cannot drift apart (KOP-461).
	detailsBytes, err := json.Marshal(agent.ContextBudgetResolvedDetails{
		ModelContextWindow:       16384,
		ModelContextWindowSource: "sidecar",
		ModelContextWindowRoute:  "bundled-llama.cpp/qwen3",
		SidecarCtxSize:           16384,
		InputBudget:              12000,
	}.DetailsMap())
	if err != nil {
		t.Fatalf("marshal details: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turn_diagnostic_events
		   (id, turn_id, seq, event_type, parent_event_id, status, operator_summary, user_summary, details_json)
		 VALUES ('ev-w', ?, 1, ?, '', 'info', '', '', ?)`,
		tid, agent.EventContextBudgetResolved, string(detailsBytes)); err != nil {
		t.Fatalf("seed event: %v", err)
	}

	timings := ExercisePhaseTimingsFromStore(ctx, store, tid)
	if timings == nil {
		t.Fatal("phase timings are nil")
	}
	if timings.ContextWindowTokens != 16384 {
		t.Fatalf("context_window_tokens = %d, want 16384 (the window the turn recorded)", timings.ContextWindowTokens)
	}
	if timings.ContextWindowSource != "sidecar" {
		t.Fatalf("context_window_source = %q, want sidecar", timings.ContextWindowSource)
	}
	if timings.InputBudgetTokens != 12000 {
		t.Fatalf("input_budget_tokens = %d, want 12000", timings.InputBudgetTokens)
	}
}
