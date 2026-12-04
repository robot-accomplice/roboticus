package pipeline

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"kopos/internal/db"
	"kopos/internal/llm"
	"kopos/internal/pipeline/classify"
	"kopos/internal/pipeline/posturn"
	"kopos/internal/pipeline/trace"

	"kopos/internal/session"
	"kopos/testutil"
)

func TestPostTurnIngest_NilWorker(t *testing.T) {
	// No background worker means nothing can run asynchronously, and ingest is entirely async work.
	// The contract is that the call returns having done nothing -- and crucially that it does NOT
	// fall back to doing the work INLINE, which would put memory ingestion on the turn's critical
	// path and stall the reply the user is waiting for.
	p := &Pipeline{} // no bgWorker

	done := make(chan struct{})
	go func() {
		p.PostTurnIngest(context.Background(), NewSession("s", "a", "n"), "t1", "content")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("PostTurnIngest blocked with no background worker: ingest is running inline on the turn's critical path")
	}
}

func TestPostTurnIngest_EmptyContent(t *testing.T) {
	// What this test can and cannot prove, stated because three fixtures were built before it was
	// clear:
	//
	// The `assistantContent == ""` guard is DEFENSE IN DEPTH, not independently observable. Removing
	// it entirely changes nothing measurable, because posturn.ChunkText("") yields no chunks and every
	// downstream step is a no-op on empty content. A mutation deleting the guard passes, and no
	// assertion on the empty turn can fix that -- the guard's value is that it skips the work, not
	// that it changes the result.
	//
	// So the load-bearing assertion here is the OTHER half: a real turn must actually be ingested.
	// That one is sensitive, and it is what makes the empty-turn check meaningful rather than
	// vacuous -- without it, "zero rows for an empty turn" would also pass for a PostTurnIngest that
	// had stopped working altogether.
	//
	// An embeddings client is required or the contrast is unobservable: storeChunkEmbedding returns
	// early without one, so a pipeline lacking it writes nothing for EITHER turn. The nil-provider
	// client falls back to n-gram hashing, which is the local/offline path.
	store := testutil.TempStore(t)
	sess := NewSession("s", "a", "n")
	sess.AddUserMessage("what is the deployment procedure")

	worker := testutil.BGWorker(t, 2)
	p := &Pipeline{store: store, bgWorker: worker, classifiers: classify.Set{Embeddings: llm.NewEmbeddingClient(nil)}}
	p.PostTurnIngest(context.Background(), sess, "t-empty", "")
	worker.Drain(5 * time.Second)
	if n := chunkEmbeddingCount(t, store, "t-empty"); n != 0 {
		t.Errorf("an EMPTY turn produced %d chunk embedding(s), want 0", n)
	}

	worker2 := testutil.BGWorker(t, 2)
	p2 := &Pipeline{store: store, bgWorker: worker2, classifiers: classify.Set{Embeddings: llm.NewEmbeddingClient(nil)}}
	p2.PostTurnIngest(context.Background(), sess, "t-real", "Promote the release branch, then run the migration.")
	worker2.Drain(5 * time.Second)
	if n := chunkEmbeddingCount(t, store, "t-real"); n == 0 {
		t.Error("a real turn produced NO chunk embeddings: post-turn ingest is not running at all, so the empty-turn check above proves nothing")
	}
}

// chunkEmbeddingCount counts the embeddings PostTurnIngest writes for a turn. It is the observable
// effect of ingestion having run at all.
func chunkEmbeddingCount(t *testing.T, store *db.Store, turnID string) int {
	t.Helper()
	var n int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM embeddings WHERE source_table = 'session_messages' AND source_id = ?`, turnID).Scan(&n); err != nil {
		t.Fatalf("count embeddings: %v", err)
	}
	return n
}

func TestReflectOnTurn_UsesPersistedTurnArtifacts(t *testing.T) {
	store := testutil.TempStore(t)
	p := &Pipeline{store: store}
	ctx := context.Background()

	sess, err := store.FindOrCreateSession(ctx, "agent-reflect", "scope:reflect")
	if err != nil {
		t.Fatalf("FindOrCreateSession: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id) VALUES (?, ?)`,
		"turn-reflect", sess.ID,
	); err != nil {
		t.Fatalf("insert turn: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status, duration_ms)
		 VALUES
		   ('tc-1', 'turn-reflect', 'search_memories', '{}', 'ok', 'success', 1200),
		   ('tc-2', 'turn-reflect', 'bash', '{}', 'error: denied', 'error', 350)`,
	); err != nil {
		t.Fatalf("insert tool calls: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO pipeline_traces (id, turn_id, session_id, total_ms, stages_json)
		 VALUES ('pt-1', 'turn-reflect', ?, 2200, '[]')`,
		sess.ID,
	); err != nil {
		t.Fatalf("insert pipeline trace: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`UPDATE pipeline_traces
		    SET inference_params_json = ?
		  WHERE id = 'pt-1'`,
		(&trace.InferenceParams{
			ModelActual:     "ollama/llama3",
			ReactTurns:      2,
			GuardViolations: []string{"rewrite_tracking"},
			GuardRetried:    true,
		}).JSON(),
	); err != nil {
		t.Fatalf("seed inference params: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO model_selection_events
		     (id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model, user_excerpt, candidates_json)
		 VALUES ('mse-1', 'turn-reflect', ?, 'agent-reflect', 'api', 'ollama/llama3', 'router', 'ollama/llama3', 'find something relevant', '[]')`,
		sess.ID,
	); err != nil {
		t.Fatalf("insert model selection event: %v", err)
	}

	live := session.New(sess.ID, sess.AgentID, "TestBot")
	live.AddUserMessage("find something relevant")
	live.AddAssistantMessage("final answer after tools", nil)

	p.postTurn().ReflectOnTurn(ctx, "turn-reflect", "find something relevant", live, posturn.ExecutiveGrowthResult{
		QuestionsOpened:     2,
		QuestionsResolved:   1,
		AssumptionsRecorded: 3,
	}, "")

	var content string
	var contentJSON sql.NullString
	if err := store.QueryRowContext(ctx,
		`SELECT content, content_json
		   FROM episodic_memory
		  WHERE classification = 'episode_summary'
		  ORDER BY created_at DESC, rowid DESC
		  LIMIT 1`,
	).Scan(&content, &contentJSON); err != nil {
		t.Fatalf("load episode summary: %v", err)
	}
	if content == "" {
		t.Fatal("episode summary content should not be empty")
	}
	if !containsAll(content,
		"Actions: search_memories",
		"bash",
		"Errors: error: denied",
		"Duration: 2s",
		"Model: ollama/llama3",
		"ReactTurns: 2",
		"GuardViolations: rewrite_tracking",
		"GuardRetried: yes",
		"ExecutiveQuestionsOpened: 2",
		"ExecutiveQuestionsResolved: 1",
		"ExecutiveAssumptions: 3",
	) {
		t.Fatalf("episode summary did not reflect persisted turn artifacts: %q", content)
	}
	if !contentJSON.Valid || !strings.Contains(contentJSON.String, "\"ModelUsed\":\"ollama/llama3\"") || !strings.Contains(contentJSON.String, "\"QuestionsOpened\":2") {
		t.Fatalf("episode summary JSON did not carry structured payload: %+v", contentJSON)
	}
}

func TestReflectOnTurn_AppendsProceduralLearningCapturedEvent(t *testing.T) {
	store := testutil.TempStore(t)
	p := &Pipeline{store: store}
	ctx := context.Background()

	sess, err := store.FindOrCreateSession(ctx, "agent-reflect-event", "scope:reflect")
	if err != nil {
		t.Fatalf("FindOrCreateSession: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id) VALUES (?, ?)`,
		"turn-reflect-event", sess.ID,
	); err != nil {
		t.Fatalf("insert turn: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turn_diagnostics (id, turn_id, session_id, channel, status)
		 VALUES (?, ?, ?, 'api', 'ok')`,
		"td-reflect-event", "turn-reflect-event", sess.ID,
	); err != nil {
		t.Fatalf("insert turn diagnostics: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status, duration_ms)
		 VALUES ('tc-r-1', 'turn-reflect-event', 'obsidian_write', '{}', 'ok', 'success', 50)`,
	); err != nil {
		t.Fatalf("insert tool call: %v", err)
	}

	live := session.New(sess.ID, sess.AgentID, "TestBot")
	live.AddUserMessage("Create a reusable runbook note and capture what worked.")
	live.AddAssistantMessage("Created the runbook note successfully.", nil)
	live.SetVerificationEvidence(&session.VerificationEvidence{
		HasEvidence: true,
		HasGaps:     false,
		EvidenceItems: []string{
			"[tool_artifact, canonical] obsidian_note Vault/runbook.md sha256=abc",
		},
	})

	p.postTurn().ReflectOnTurn(ctx, "turn-reflect-event", "Create a reusable runbook note and capture what worked.", live, posturn.ExecutiveGrowthResult{}, "")

	var detailsJSON string
	if err := store.QueryRowContext(ctx,
		`SELECT details_json
		   FROM turn_diagnostic_events
		  WHERE turn_id = ? AND event_type = 'procedural_learning_captured'
		  ORDER BY seq DESC LIMIT 1`,
		"turn-reflect-event",
	).Scan(&detailsJSON); err != nil {
		t.Fatalf("query procedural learning event: %v", err)
	}
	if !strings.Contains(detailsJSON, `"promotion_state":"captured_only"`) {
		t.Fatalf("details_json = %q, want captured_only promotion state", detailsJSON)
	}
	// The "partial" outcome assertion was removed: it came from VerifierPassed=false, and the
	// verifier was deleted in ad43dc6e. Outcome polarity now follows the turn's own status
	// (see TestReflectOnTurn_UsesTurnDiagnosticsStatusForOutcomePolarity).
}

func TestReflectOnTurn_UsesTurnDiagnosticsStatusForOutcomePolarity(t *testing.T) {
	store := testutil.TempStore(t)
	p := &Pipeline{store: store}
	ctx := context.Background()

	sess, err := store.FindOrCreateSession(ctx, "agent-reflect-degraded", "scope:reflect")
	if err != nil {
		t.Fatalf("FindOrCreateSession: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id) VALUES (?, ?)`,
		"turn-reflect-degraded", sess.ID,
	); err != nil {
		t.Fatalf("insert turn: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turn_diagnostics (id, turn_id, session_id, channel, status)
		 VALUES (?, ?, ?, 'api', 'degraded')`,
		"td-reflect-degraded", "turn-reflect-degraded", sess.ID,
	); err != nil {
		t.Fatalf("insert turn diagnostics: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status, duration_ms)
		 VALUES ('tc-rd-1', 'turn-reflect-degraded', 'write_file', '{}', 'ok', 'success', 50)`,
	); err != nil {
		t.Fatalf("insert tool call: %v", err)
	}

	live := session.New(sess.ID, sess.AgentID, "TestBot")
	live.AddUserMessage("Create the rollout note exactly.")
	live.AddAssistantMessage("Created the rollout note successfully.", nil)
	live.SetVerificationEvidence(&session.VerificationEvidence{
		HasEvidence: true,
		HasGaps:     true,
		EvidenceItems: []string{
			"[tool_artifact, canonical] workspace_file tmp/out.txt sha256=abc",
		},
	})

	p.postTurn().ReflectOnTurn(ctx, "turn-reflect-degraded", "Create the rollout note exactly.", live, posturn.ExecutiveGrowthResult{}, "")

	var detailsJSON string
	if err := store.QueryRowContext(ctx,
		`SELECT details_json
		   FROM turn_diagnostic_events
		  WHERE turn_id = ? AND event_type = 'procedural_learning_captured'
		  ORDER BY seq DESC LIMIT 1`,
		"turn-reflect-degraded",
	).Scan(&detailsJSON); err != nil {
		t.Fatalf("query procedural learning event: %v", err)
	}
	if !strings.Contains(detailsJSON, `"outcome":"partial"`) {
		t.Fatalf("details_json = %q, want partial outcome", detailsJSON)
	}
}

func TestReflectOnTurn_GuardViolatingPartialEpisodeIsNonReinforcing(t *testing.T) {
	store := testutil.TempStore(t)
	p := &Pipeline{store: store}
	ctx := context.Background()

	sess, err := store.FindOrCreateSession(ctx, "agent-reflect-stale", "scope:reflect")
	if err != nil {
		t.Fatalf("FindOrCreateSession: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id) VALUES (?, ?)`,
		"turn-reflect-stale", sess.ID,
	); err != nil {
		t.Fatalf("insert turn: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turn_diagnostics (id, turn_id, session_id, channel, status)
		 VALUES (?, ?, ?, 'api', 'degraded')`,
		"td-reflect-stale", "turn-reflect-stale", sess.ID,
	); err != nil {
		t.Fatalf("insert turn diagnostics: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO pipeline_traces (id, turn_id, session_id, total_ms, stages_json, inference_params_json)
		 VALUES ('pt-reflect-stale', ?, ?, 1200, '[]', ?)`,
		"turn-reflect-stale", sess.ID,
		(&trace.InferenceParams{
			ModelActual:     "openrouter/openai/gpt-4o-mini",
			ReactTurns:      2,
			GuardViolations: []string{"execution_truth"},
			GuardRetried:    true,
		}).JSON(),
	); err != nil {
		t.Fatalf("seed pipeline trace: %v", err)
	}

	live := session.New(sess.ID, sess.AgentID, "TestBot")
	live.AddUserMessage("Can you use the Playwright MCP to surf the page?")
	live.AddAssistantMessage("I cannot use Playwright in this session.", nil)

	p.postTurn().ReflectOnTurn(ctx, "turn-reflect-stale", "Can you use the Playwright MCP to surf the page?", live, posturn.ExecutiveGrowthResult{}, "")

	var state, reason string
	var importance int
	if err := store.QueryRowContext(ctx,
		`SELECT memory_state, COALESCE(state_reason, ''), importance
		   FROM episodic_memory
		  WHERE classification = 'episode_summary'
		  ORDER BY created_at DESC, rowid DESC
		  LIMIT 1`,
	).Scan(&state, &reason, &importance); err != nil {
		t.Fatalf("load episode summary disposition: %v", err)
	}
	if state != "stale" {
		t.Fatalf("memory_state = %q, want stale", state)
	}
	if reason != "non-reinforcing episode outcome" {
		t.Fatalf("state_reason = %q, want non-reinforcing episode outcome", reason)
	}
	if importance >= 8 {
		t.Fatalf("importance = %d, want demoted non-reinforcing episode", importance)
	}
}

func containsAll(haystack string, needles ...string) bool {
	for _, needle := range needles {
		if !strings.Contains(haystack, needle) {
			return false
		}
	}
	return true
}
