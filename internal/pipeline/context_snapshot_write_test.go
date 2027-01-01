package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

// TestRecordContextSnapshot_PersistsRetrievalCountableRow pins the #5 port-gap fix: the Go
// pipeline now writes a context_snapshots row per turn with memory_tokens populated, which is
// exactly what RetrievalQualityAvg counts for retrieval_hits — blind (0) before because nothing
// wrote the table in Go.
func TestRecordContextSnapshot_PersistsRetrievalCountableRow(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	mustExec := func(q string, a ...any) {
		if _, err := store.ExecContext(ctx, q, a...); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(`INSERT INTO sessions (id, agent_id) VALUES ('sess-1','agent-1')`)
	mustExec(`INSERT INTO turns (id, session_id) VALUES ('turn-1','sess-1')`)

	p := &Pipeline{store: store}
	pc := &pipelineContext{turnID: "turn-1", session: &Session{ID: "sess-1"}, cfg: Config{ModelOverride: "test-model"}}
	p.recordContextSnapshot(ctx, pc) // nothing assembled yet: no row
	pc.session.SetAssembledContext(assembledForTest(8000, 100, 250, 300, 4))
	p.recordContextSnapshot(ctx, pc)

	var memTok, depth int64
	var model string
	if err := store.QueryRowContext(ctx,
		`SELECT memory_tokens, history_depth, model FROM context_snapshots WHERE turn_id='turn-1'`).Scan(&memTok, &depth, &model); err != nil {
		t.Fatalf("context_snapshot not written (#5): %v", err)
	}
	if memTok != 250 {
		t.Errorf("memory_tokens must persist (drives retrieval_hits), got %d", memTok)
	}
	var rows int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM context_snapshots`).Scan(&rows); err != nil || rows != 1 {
		t.Errorf("rows = %d (%v), want one: a turn with no assembly records none", rows, err)
	}
	if depth != 4 || model != "test-model" {
		t.Errorf("snapshot fields wrong: depth=%d model=%q", depth, model)
	}
}

func assembledForTest(budget, sys, mem, hist, depth int) session.AssembledContext {
	return session.AssembledContext{Budget: budget, SystemTokens: sys, MemoryTokens: mem, HistoryTokens: hist, HistoryDepth: depth}
}
