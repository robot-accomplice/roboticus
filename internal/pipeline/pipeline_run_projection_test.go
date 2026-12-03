// Code organization: test file split from pipeline_run_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kopos/internal/db"
	"kopos/internal/pipeline/guards"
	"kopos/testutil"
)

// Six TestPipeline_Run_Verifier* tests lived here. Each one asserted that the verifier
// pass fired a SECOND inference on an already-complete answer. The verifier is deleted,
// so every one of them now asserts a round trip that must never happen again: they are
// not re-homed, because the behavior they pinned is the behavior being removed.
// What remains in this file is the count-only output projection, which is a
// deterministic post-processing step with no model call.

func TestPipeline_Run_CountOnlyOutputProjectsInspectionCount(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &countOnlyRawListingExecutor{},
		Guards:   guards.DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Count markdown files recursively in the workspace and return only the number.",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if outcome.Content != "3" {
		t.Fatalf("outcome content = %q, want bare projected count", outcome.Content)
	}

	var stored string
	if err := store.QueryRowContext(context.Background(),
		`SELECT content FROM session_messages WHERE session_id = ? AND role = 'assistant' ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&stored); err != nil {
		t.Fatalf("query stored assistant message: %v", err)
	}
	if stored != "3" {
		t.Fatalf("stored assistant message = %q, want projected count", stored)
	}
}

func TestPipeline_Run_MarkdownCountAndMethodDirect(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "docs")
	if err := os.MkdirAll(filepath.Join(docs, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		filepath.Join(docs, "one.md"),
		filepath.Join(docs, "two.markdown"),
		filepath.Join(docs, "nested", "three.md"),
	} {
		if err := os.WriteFile(path, []byte("# test"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:        store,
		Executor:     exec,
		Workspace:    root,
		AllowedPaths: []string{root},
	})

	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Pause that topic and count markdown files recursively in " + docs + ". Report the count and the tool-backed method.",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "3 markdown files") || !strings.Contains(outcome.Content, "**/*.md") {
		t.Fatalf("outcome content = %q, want count and method", outcome.Content)
	}

	calls, err := db.NewToolsRepository(store).ListByTurn(context.Background(), outcome.TurnID)
	if err != nil {
		t.Fatalf("list tool calls: %v", err)
	}
	if len(calls) != 1 || calls[0].ToolName != "glob_files" || calls[0].Status != "success" {
		t.Fatalf("tool calls = %+v, want successful glob_files proof", calls)
	}
}

func TestPipeline_Run_CountOnlyProjectionPrefersExactNumericToolEvidence(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &countOnlyExactToolResultExecutor{},
		Guards:   guards.DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Count markdown files recursively in the workspace and return only the number.",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if outcome.Content != "97" {
		t.Fatalf("outcome content = %q, want exact numeric tool result", outcome.Content)
	}
}
