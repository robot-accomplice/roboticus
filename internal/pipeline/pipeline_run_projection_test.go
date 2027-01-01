// Code organization: test file split from pipeline_run_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// Six TestPipeline_Run_Verifier* tests lived here. Each one asserted that the verifier
// pass fired a SECOND inference on an already-complete answer. The verifier is deleted,
// so every one of them now asserts a round trip that must never happen again: they are
// not re-homed, because the behavior they pinned is the behavior being removed.
// The count-only output projection tests are removed with the projection (2026-12-08):
// the model meets an output contract; the framework no longer writes the number.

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
