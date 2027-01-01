package turnanalysis

import (
	"context"
	"errors"
	"strings"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

func TestAnalyzeWithoutLLMUsesHeuristicFallback(t *testing.T) {
	store := testutil.TempStore(t)
	seedAnalyzableTurn(t, store, "turn-analysis")

	result, err := Analyze(context.Background(), store, nil, "turn-analysis")
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}

	if result.Status != "complete" {
		t.Fatalf("Status = %q, want complete", result.Status)
	}
	if result.AnalysisModel != "" {
		t.Fatalf("AnalysisModel = %q, want empty model for heuristic fallback", result.AnalysisModel)
	}
	if result.TokensIn != 0 || result.TokensOut != 0 || result.Cost != 0 {
		t.Fatalf("fallback analysis should not report LLM usage, got in=%d out=%d cost=%f", result.TokensIn, result.TokensOut, result.Cost)
	}
	if len(result.HeuristicTips) == 0 {
		t.Fatal("expected seeded turn to produce heuristic tips")
	}
	if !strings.Contains(result.Analysis, "Heuristic analysis:") {
		t.Fatalf("Analysis = %q, want heuristic summary", result.Analysis)
	}
	if result.Summary != result.Analysis {
		t.Fatalf("Summary = %q, want Analysis alias %q", result.Summary, result.Analysis)
	}
	if len(result.Recommendations) == 0 {
		t.Fatal("expected recommendations derived from heuristic tips")
	}
}

func TestAnalyzeIsPostHocAndDoesNotMutateRuntimeState(t *testing.T) {
	ctx := context.Background()
	store := testutil.TempStore(t)
	seedAnalyzableTurn(t, store, "turn-readonly")
	before := countObservedRuntimeRows(t, store)

	if _, err := Analyze(ctx, store, nil, "turn-readonly"); err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}

	after := countObservedRuntimeRows(t, store)
	if after != before {
		t.Fatalf("Analyze mutated runtime state rows: before=%d after=%d", before, after)
	}
}

func TestAnalyzeUnknownTurnReturnsNotFound(t *testing.T) {
	store := testutil.TempStore(t)

	_, err := Analyze(context.Background(), store, nil, "missing-turn")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("Analyze error = %v, want ErrNotFound", err)
	}
}

func seedAnalyzableTurn(t *testing.T, store *db.Store, turnID string) {
	t.Helper()
	ctx := context.Background()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES ('session-turnstate', 'agent-turnstate', 'test-turnstate')`,
	); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id, model, tokens_in, tokens_out, cost)
		 VALUES (?, 'session-turnstate', 'test/model', 5000, 400, 0.02)`,
		turnID,
	); err != nil {
		t.Fatalf("insert turn: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO context_snapshots (
			turn_id, complexity_level, token_budget, system_prompt_tokens, memory_tokens, history_tokens, history_depth, model
		) VALUES (?, 'L2', 6000, 2800, 100, 2700, 1, 'test/model')`,
		turnID,
	); err != nil {
		t.Fatalf("insert context snapshot: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status, duration_ms)
		 VALUES ('tool-turnstate-1', ?, 'http_fetch', '{}', 'timeout', 'error', 50)`,
		turnID,
	); err != nil {
		t.Fatalf("insert tool call: %v", err)
	}
}

func countObservedRuntimeRows(t *testing.T, store *db.Store) int {
	t.Helper()
	ctx := context.Background()
	var total int
	for _, table := range []string{
		"turns",
		"session_messages",
		"tool_calls",
		"turn_diagnostics",
		"policy_decisions",
		"agency_decisions",
	} {
		var count int
		if err := store.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&count); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		total += count
	}
	return total
}
