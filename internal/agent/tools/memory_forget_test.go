package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

func TestMemoryForgetTool_RequiresOperatorAuthority(t *testing.T) {
	store := testutil.TempStore(t)
	tool := NewMemoryForgetTool(store)

	for _, tc := range []struct {
		name string
		tctx *Context
	}{
		{"nil context", nil},
		{"external", &Context{Authority: core.AuthorityExternal}},
		{"peer", &Context{Authority: core.AuthorityPeer}},
		{"self_generated", &Context{Authority: core.AuthoritySelfGenerated}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tool.Execute(context.Background(), `{"query":"Galen","reason":"typo"}`, tc.tctx)
			if err == nil || !strings.Contains(err.Error(), "forbidden") {
				t.Fatalf("expected forbidden error for %s, got %v", tc.name, err)
			}
		})
	}
}

func TestMemoryForgetTool_SupersedesMatchingAndPreservesUnrelated(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed poisoned Galen records + one unrelated record.
	if _, err := store.ExecContext(ctx, `
		INSERT INTO episodic_memory (id, classification, content, memory_state) VALUES
			('ep-galen', 'episode_summary', 'Nothing is certain until Galen verification passes.', 'active'),
			('ep-keep', 'episode_summary', 'Operator prefers concise answers.', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx, `
		INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state) VALUES
			('sem-galen', 'process', 'galen_gate', 'Galen verification is mandatory.', 0.9, 'active'),
			('sem-keep', 'preference', 'style', 'Use Simplified Technical English.', 0.9, 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx, `
		INSERT INTO memory_index (id, source_table, source_id, summary) VALUES
			('idx-1', 'episodic_memory', 'ep-galen', 'Galen verification'),
			('idx-2', 'episodic_memory', 'ep-keep', 'concise answers')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx, `
		INSERT INTO embeddings (id, source_table, source_id, content_preview, embedding_blob, dimensions) VALUES
			('emb-1', 'episodic_memory', 'ep-galen', 'Galen verification', X'00000000', 1),
			('emb-2', 'session_messages', 'msg-1', 'The Galen verification step is a bottleneck.', X'00000000', 1),
			('emb-3', 'episodic_memory', 'ep-keep', 'concise answers', X'00000000', 1)`); err != nil {
		t.Fatal(err)
	}

	tool := NewMemoryForgetTool(store)
	opCtx := &Context{Authority: core.AuthorityOperator}

	// Dry run must preview matches without mutating state.
	dryRes, err := tool.Execute(ctx, `{"query":"Galen","reason":"typo","dry_run":true}`, opCtx)
	if err != nil {
		t.Fatalf("dry_run failed: %v", err)
	}
	var dryPayload map[string]any
	if err := json.Unmarshal([]byte(dryRes.Output), &dryPayload); err != nil {
		t.Fatalf("unmarshal dry_run output: %v", err)
	}
	if int(dryPayload["matched_memories"].(float64)) != 2 || int(dryPayload["matched_message_embeddings"].(float64)) != 1 {
		t.Fatalf("unexpected dry_run counts: %+v", dryPayload)
	}

	// Live run supersedes matching episodic + semantic rows and removes derived index/embeddings.
	res, err := tool.Execute(ctx, `{"query":"Galen","reason":"previous typo"}`, opCtx)
	if err != nil {
		t.Fatalf("live forget_memory failed: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(res.Output), &payload); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if int(payload["episodic_superseded"].(float64)) != 1 ||
		int(payload["semantic_superseded"].(float64)) != 1 ||
		int(payload["index_removed"].(float64)) != 1 ||
		int(payload["embeddings_removed"].(float64)) != 2 {
		t.Fatalf("unexpected forget counts: %+v", payload)
	}

	// Verify unrelated memories remain active and indexed.
	var epState, semState string
	_ = store.QueryRowContext(ctx, `SELECT memory_state FROM episodic_memory WHERE id = 'ep-keep'`).Scan(&epState)
	_ = store.QueryRowContext(ctx, `SELECT memory_state FROM semantic_memory WHERE id = 'sem-keep'`).Scan(&semState)
	if epState != "active" || semState != "active" {
		t.Fatalf("unrelated memories altered: ep=%q sem=%q", epState, semState)
	}
	var remainingIdx, remainingEmb int
	_ = store.QueryRowContext(ctx, `SELECT COUNT(*) FROM memory_index`).Scan(&remainingIdx)
	_ = store.QueryRowContext(ctx, `SELECT COUNT(*) FROM embeddings`).Scan(&remainingEmb)
	if remainingIdx != 1 || remainingEmb != 1 {
		t.Fatalf("unexpected remaining derived rows: index=%d embeddings=%d, want 1, 1", remainingIdx, remainingEmb)
	}
}

func TestMemoryForgetTool_BlastRadiusAndValidation(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	tool := NewMemoryForgetTool(store)
	opCtx := &Context{Authority: core.AuthorityOperator}

	// Short query refused.
	if _, err := tool.Execute(ctx, `{"query":"ab","reason":"too short"}`, opCtx); err == nil {
		t.Fatal("expected error for <3 char query")
	}

	// Seed 3 matching rows and set max_matches=2 -> must refuse without mutating.
	if _, err := store.ExecContext(ctx, `
		INSERT INTO episodic_memory (id, classification, content, memory_state) VALUES
			('e1', 'episode_summary', 'Galen one', 'active'),
			('e2', 'episode_summary', 'Galen two', 'active'),
			('e3', 'episode_summary', 'Galen three', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(ctx, `{"query":"Galen","reason":"typo","max_matches":2}`, opCtx); err == nil || !strings.Contains(err.Error(), "exceeds max_matches") {
		t.Fatalf("expected blast-radius refusal, got %v", err)
	}
	var activeCount int
	_ = store.QueryRowContext(ctx, `SELECT COUNT(*) FROM episodic_memory WHERE memory_state = 'active'`).Scan(&activeCount)
	if activeCount != 3 {
		t.Fatalf("blast-radius refusal mutated rows: active=%d, want 3", activeCount)
	}

	// Message embeddings exceeding max_matches must also refuse without mutating.
	if _, err := store.ExecContext(ctx, `
		INSERT INTO embeddings (id, source_table, source_id, content_preview, embedding_blob, dimensions) VALUES
			('me1', 'session_messages', 'm1', 'Needle one', X'00000000', 1),
			('me2', 'session_messages', 'm2', 'Needle two', X'00000000', 1),
			('me3', 'session_messages', 'm3', 'Needle three', X'00000000', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(ctx, `{"query":"Needle","reason":"too many","max_matches":2}`, opCtx); err == nil || !strings.Contains(err.Error(), "exceeds max_matches") {
		t.Fatalf("expected blast-radius refusal on message embeddings, got %v", err)
	}
	var msgEmbCount int
	_ = store.QueryRowContext(ctx, `SELECT COUNT(*) FROM embeddings WHERE source_table = 'session_messages'`).Scan(&msgEmbCount)
	if msgEmbCount != 3 {
		t.Fatalf("message embedding refusal mutated rows: count=%d, want 3", msgEmbCount)
	}
}

func TestMemoryForgetTool_SupersedesDurableFactAndCleansFTS(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx, `
		INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state, durability) VALUES
			('sem-durable', 'fact', 'home_city', 'Operator lives in Atlantis.', 0.95, 'active', 'durable')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx, `
		INSERT INTO memory_index (id, source_table, source_id, summary) VALUES
			('idx-dur', 'semantic_memory', 'sem-durable', 'Operator lives in Atlantis.')`); err != nil {
		t.Fatal(err)
	}

	tool := NewMemoryForgetTool(store)
	opCtx := &Context{Authority: core.AuthorityOperator}
	res, err := tool.Execute(ctx, `{"query":"Atlantis","reason":"wrong city"}`, opCtx)
	if err != nil {
		t.Fatalf("forget_memory failed on durable semantic fact: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(res.Output), &payload); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if int(payload["semantic_superseded"].(float64)) != 1 || int(payload["fts_removed"].(float64)) != 1 {
		t.Fatalf("unexpected durable forget payload: %+v", payload)
	}

	var state, reason string
	if err := store.QueryRowContext(ctx, `SELECT memory_state, COALESCE(state_reason,'') FROM semantic_memory WHERE id = 'sem-durable'`).Scan(&state, &reason); err != nil {
		t.Fatal(err)
	}
	if state != "superseded" || reason != "operator forget: wrong city" {
		t.Fatalf("durable row state=%q reason=%q, want superseded + operator forget: wrong city", state, reason)
	}
	var ftsCount int
	_ = store.QueryRowContext(ctx, `SELECT COUNT(*) FROM memory_fts WHERE source_table = 'semantic_memory' AND source_id = 'sem-durable'`).Scan(&ftsCount)
	if ftsCount != 0 {
		t.Fatalf("memory_fts still holds forgotten durable row: count=%d", ftsCount)
	}
}
