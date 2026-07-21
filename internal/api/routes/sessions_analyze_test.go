package routes

import (
	"context"
	"path/filepath"
	"testing"

	"roboticus/internal/db"
)

// TestLoadSessionTurnsForAnalysis_BatchesWithoutLosingData pins the 2N+1 fix.
//
// The loader issued a per-turn snapshot query AND a per-turn tool-count query from INSIDE the
// open turns cursor: 2N+1 queries, and worse than a plain N+1 because the inner reads ran while
// the outer cursor was held on a store whose writer is serialized. It is now three queries
// regardless of session length.
//
// The point of this test is that the collapse did not change the ANSWER: a perf fix that quietly
// drops a turn's snapshot or miscounts its tool calls is a correctness regression wearing a
// speed-up's clothes. Per-turn values must still land on the RIGHT turn.
func TestLoadSessionTurnsForAnalysis_BatchesWithoutLosingData(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "analyze.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status) VALUES ('s1','a','s1','active')`); err != nil {
		t.Fatal(err)
	}
	for _, turn := range []struct {
		id      string
		created string
	}{{"t1", "2026-01-01 00:00:01"}, {"t2", "2026-01-01 00:00:02"}} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO turns (id, session_id, model, tokens_in, tokens_out, cost, created_at)
			 VALUES (?,?,?,?,?,?,?)`, turn.id, "s1", "m", 10, 20, 0.5, turn.created); err != nil {
			t.Fatal(err)
		}
	}
	// Only t1 has a snapshot: a turn WITHOUT one must survive the join, not vanish.
	if _, err := store.ExecContext(ctx,
		`INSERT INTO context_snapshots (turn_id, token_budget, system_prompt_tokens, memory_tokens, history_tokens, history_depth, complexity_level)
		 VALUES ('t1', 8000, 100, 200, 300, 4, 'L1')`); err != nil {
		t.Fatal(err)
	}
	// t1: 2 calls, 1 failed. t2: none.
	for _, tc := range []struct{ id, turn, status string }{
		{"tc1", "t1", "success"}, {"tc2", "t1", "error"},
	} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO tool_calls (id, turn_id, tool_name, input, status) VALUES (?,?,?,?,?)`,
			tc.id, tc.turn, "x", "{}", tc.status); err != nil {
			t.Fatal(err)
		}
	}

	turns, err := loadSessionTurnsForAnalysis(ctx, store, "s1")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(turns) != 2 {
		t.Fatalf("both turns must survive the batched join, got %d", len(turns))
	}

	byID := map[string]int{}
	for i, td := range turns {
		byID[td.TurnID] = i
	}
	t1 := turns[byID["t1"]]
	if t1.TokenBudget != 8000 || t1.MemoryTokens != 200 || t1.HistoryDepth != 4 {
		t.Errorf("t1 snapshot must land on t1: %+v", t1)
	}
	if t1.ToolCallCount != 2 || t1.ToolFailureCount != 1 {
		t.Errorf("t1 tool counts wrong: calls=%d failures=%d", t1.ToolCallCount, t1.ToolFailureCount)
	}

	// t2 has neither: it must come back with zeroes, NOT with t1's values bleeding across.
	t2 := turns[byID["t2"]]
	if t2.TokenBudget != 0 || t2.ToolCallCount != 0 || t2.ToolFailureCount != 0 {
		t.Errorf("a turn with no snapshot/tool-calls must be zeroed, not inherit another turn's: %+v", t2)
	}
}
