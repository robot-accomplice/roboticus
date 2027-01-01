package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/testutil"
)

func TestPipeline_ModelShiftNoticeClassifiesDegradedSwitch(t *testing.T) {
	store := testutil.TempStore(t)
	p := &Pipeline{store: store}
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO model_selection_events
		     (id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model, user_excerpt, candidates_json, metascore_json, created_at)
		 VALUES
		     ('mse-prior', 'turn-prior', 'session-1', 'agent-1', 'api', 'openrouter/openai/gpt-4o-mini', 'routed', 'openrouter/openai/gpt-4o-mini', 'prior', '[]', NULL, datetime('now', '-1 minute'))`,
	); err != nil {
		t.Fatalf("seed prior model selection: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO model_selection_events
		     (id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model, user_excerpt, candidates_json, metascore_json, created_at)
		 VALUES
		     ('mse-current', 'turn-current', 'session-1', 'agent-1', 'api', 'ollama/qwen32b-tq', 'routed', 'openrouter/openai/gpt-4o-mini', 'current', '[]',
		      '[{"model":"openai/gpt-4o-mini","provider":"openrouter","breakdown":{"final_score":0.91}},{"model":"qwen32b-tq","provider":"ollama","selected":true,"breakdown":{"final_score":0.20}}]',
		      datetime('now'))`,
	); err != nil {
		t.Fatalf("seed current model selection: %v", err)
	}

	outcome := &Outcome{Model: "ollama/qwen32b-tq"}
	p.annotateModelShiftNotice(ctx, outcome, "session-1", "turn-current")

	if outcome.ModelShiftFrom != "openrouter/openai/gpt-4o-mini" {
		t.Fatalf("ModelShiftFrom = %q", outcome.ModelShiftFrom)
	}
	if outcome.ModelShiftTo != "ollama/qwen32b-tq" {
		t.Fatalf("ModelShiftTo = %q", outcome.ModelShiftTo)
	}
	if !outcome.ModelShiftDegraded {
		t.Fatal("expected degraded switch")
	}
	if outcome.ModelShiftWarning == "" {
		t.Fatal("expected warning text")
	}
}

func TestPipeline_ModelShiftNoticeNeutralWithoutComparativeEvidence(t *testing.T) {
	store := testutil.TempStore(t)
	p := &Pipeline{store: store}
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO model_selection_events
		     (id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model, user_excerpt, candidates_json, metascore_json, created_at)
		 VALUES
		     ('mse-prior', 'turn-prior', 'session-1', 'agent-1', 'api', 'moonshot/kimi-k2.6', 'routed', 'moonshot/kimi-k2.6', 'prior', '[]', NULL, datetime('now', '-1 minute')),
		     ('mse-current', 'turn-current', 'session-1', 'agent-1', 'api', 'openrouter/ai21/jamba-large-1.7', 'routed', 'moonshot/kimi-k2.6', 'current', '[]', NULL, datetime('now'))`,
	); err != nil {
		t.Fatalf("seed model selections: %v", err)
	}

	outcome := &Outcome{Model: "openrouter/ai21/jamba-large-1.7"}
	p.annotateModelShiftNotice(ctx, outcome, "session-1", "turn-current")

	if outcome.ModelShiftFrom != "moonshot/kimi-k2.6" {
		t.Fatalf("ModelShiftFrom = %q", outcome.ModelShiftFrom)
	}
	if outcome.ModelShiftDegraded {
		t.Fatal("did not expect degraded switch without comparative evidence")
	}
}
