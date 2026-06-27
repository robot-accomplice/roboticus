package pipeline

import (
	"context"
	"testing"

	"roboticus/testutil"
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
	mustExec(`INSERT INTO sessions (id, agent_id) VALUES ('sess-1','duncan')`)
	mustExec(`INSERT INTO turns (id, session_id) VALUES ('turn-1','sess-1')`)

	p := &Pipeline{store: store}
	pc := &pipelineContext{turnID: "turn-1", session: &Session{ID: "sess-1"}, cfg: Config{ModelOverride: "test-model"}}
	p.recordContextSnapshot(ctx, pc, 8000, 100, 250, 300, 4)

	var memTok, depth int64
	var model string
	if err := store.QueryRowContext(ctx,
		`SELECT memory_tokens, history_depth, model FROM context_snapshots WHERE turn_id='turn-1'`).Scan(&memTok, &depth, &model); err != nil {
		t.Fatalf("context_snapshot not written (#5): %v", err)
	}
	if memTok != 250 {
		t.Errorf("memory_tokens must persist (drives retrieval_hits), got %d", memTok)
	}
	if depth != 4 || model != "test-model" {
		t.Errorf("snapshot fields wrong: depth=%d model=%q", depth, model)
	}
}
