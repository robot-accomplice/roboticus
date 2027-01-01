// Code organization: durable-history + RCA-instrumentation coverage for the
// early-finalizing direct stages, split from pipeline_run_direct_test.go by
// responsibility (~500-line cap).
package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

// TestPipeline_FilesystemCountDirectPersistsAssistantMessage is the RED
// reproduction for the durable-history drop behind the long_mixed_topic_continuity
// release-gate failure (RCA: behavior-shaped.json session 170ae38f, turn 8). The
// direct filesystem-count stage answers "count markdown files recursively in X /
// report the count and the method" without going through finalizeStandardResponse,
// and historically returned the assistant reply WITHOUT persisting it to
// session_messages — leaving a hole in durable history that a later turn
// reconstructs from and confabulates ("glob returned 0 files"). Every reply shown
// to the user must be recorded in the conversation history; this asserts the
// direct-count reply is persisted via the central persistDirectStageReply seam.
func TestPipeline_FilesystemCountDirectPersistsAssistantMessage(t *testing.T) {
	root := t.TempDir()
	// Two markdown files (one nested) so the recursive count is a real, non-zero number.
	if err := os.WriteFile(filepath.Join(root, "top.md"), []byte("# top"), 0o644); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(root, "sub")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "inner.md"), []byte("# inner"), 0o644); err != nil {
		t.Fatal(err)
	}

	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Workspace: root, AllowedPaths: []string{root}})

	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "count markdown files recursively in " + root + ". Report the count and the tool-backed method.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0 (direct stage should answer)", exec.calls)
	}
	if !strings.Contains(outcome.Content, "2") {
		t.Fatalf("expected count of 2 in reply, got %q", outcome.Content)
	}

	// Primary fix: the reply must be written to session_messages so durable history
	// keeps this exchange (a later continuity turn reads it back).
	var assistantCount int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM session_messages WHERE session_id = ? AND role = 'assistant'`,
		outcome.SessionID).Scan(&assistantCount); err != nil {
		t.Fatalf("count assistant messages: %v", err)
	}
	if assistantCount == 0 {
		t.Fatalf("direct-count reply was NOT persisted to session_messages (durable-history drop): assistant rows = %d", assistantCount)
	}

	var stored string
	if err := store.QueryRowContext(context.Background(),
		`SELECT content FROM session_messages WHERE session_id = ? AND role = 'assistant' ORDER BY created_at DESC LIMIT 1`,
		outcome.SessionID).Scan(&stored); err != nil {
		t.Fatalf("read persisted assistant message: %v", err)
	}
	if !strings.Contains(stored, "2") {
		t.Fatalf("persisted assistant message lost the count: %q", stored)
	}

	// Rule 14 paired fix: a direct stage that finalizes the turn early must still
	// leave a per-turn diagnostic trail. storeTurnDiagnostics drops the whole
	// summary when turn_id is unset, so the direct-count turn previously recorded
	// NOTHING — which is what made the RCA opaque. Assert the trail is now keyed to
	// the turn and persisted.
	var diagCount int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = 'filesystem_count_direct'`,
		outcome.TurnID).Scan(&diagCount); err != nil {
		t.Fatalf("count diagnostic events: %v", err)
	}
	if diagCount == 0 {
		t.Fatalf("direct-count turn left no diagnostic trail keyed to turn_id %q (Rule 14 instrumentation gap)", outcome.TurnID)
	}
}
