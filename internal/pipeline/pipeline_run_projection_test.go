// Code organization: test file split from pipeline_run_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/db"
	"roboticus/testutil"
)

func TestPipeline_Run_VerifierRetryCannotFinalizeGuardRejectedProtocolLeak(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &sequencedExecutor{responses: []string{
		"The root cause was a stale cache entry in billing.",
		`[assistant message]<|tool_call|>[{"name":"ghola","arguments":{"url":"https://example.com"}}]`,
	}}

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Explain the root cause and propose a remediation plan",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 2 {
		t.Fatalf("expected verifier to trigger exactly one retry, got %d calls", exec.calls)
	}
	if strings.Contains(outcome.Content, "tool_call") || strings.Contains(outcome.Content, "<|") {
		t.Fatalf("guard-rejected verifier retry leaked into final output: %q", outcome.Content)
	}
	if !strings.Contains(outcome.Content, "the model kept returning unusable internal output") {
		t.Fatalf("expected framework-originated blocked outcome, got %q", outcome.Content)
	}

	var stored string
	if err := store.QueryRowContext(context.Background(),
		`SELECT content FROM session_messages WHERE session_id = ? AND role = 'assistant' ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&stored); err != nil {
		t.Fatalf("query stored assistant message: %v", err)
	}
	if strings.Contains(stored, "tool_call") || strings.Contains(stored, "<|") {
		t.Fatalf("stored assistant message leaked guard-rejected verifier retry: %q", stored)
	}
}

func TestPipeline_Run_VerifierRequestsRevisionForUnsupportedSubgoalEvidence(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &sequencedExecutor{responses: []string{
		"The root cause was a stale billing cache, and the affected systems were billing and ledger.",
		"The root cause was a stale billing cache. The available evidence confirms impact to billing, but ledger still needs verification.",
	}}

	pipe := New(PipelineDeps{
		Store:     store,
		Executor:  exec,
		Guards:    DefaultGuardChain(),
		Retriever: &stubRetriever{result: "[Active Memory]\n\n[Retrieved Evidence]\n1. [semantic, 0.90] Billing service cache invalidation failed after deploy\n\n[Gaps]\n- No relationship/entity data found"},
	})

	cfg := PresetAPI()
	cfg.GuardSet = GuardSetNone
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.TaskOperatingState = "test"
	input := Input{
		Content: "Create a report that explains the root cause and identifies which systems were affected.",
		AgentID: "test-agent",
	}

	outcome, err := pipe.Run(context.Background(), cfg, input)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 2 {
		t.Fatalf("expected verifier to trigger a second inference, got %d calls", exec.calls)
	}
	if !strings.Contains(strings.ToLower(outcome.Content), "needs verification") {
		t.Fatalf("expected revised content to acknowledge unsupported affected-system claim, got %q", outcome.Content)
	}
}

func TestPipeline_Run_VerifierRetryRechecksFinalArtifactClaims(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &mismatchedArtifactRetryExecutor{}

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.GuardSet = GuardSetNone
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Create tmp/out.txt containing exactly: hello",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 2 {
		t.Fatalf("expected verifier to trigger exactly one retry, got %d calls", exec.calls)
	}
	if outcome.Content != "I wrote tmp/out.txt containing exactly hello." {
		t.Fatalf("expected best available retry content to be preserved, got %q", outcome.Content)
	}

	var turnID string
	if err := store.QueryRowContext(context.Background(),
		`SELECT id FROM turns WHERE session_id = ? ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&turnID); err != nil {
		t.Fatalf("query turn id: %v", err)
	}

	var rechecked int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = ?`,
		turnID, "verifier_retry_rechecked",
	).Scan(&rechecked); err != nil {
		t.Fatalf("query verifier recheck event: %v", err)
	}
	if rechecked != 1 {
		t.Fatalf("verifier_retry_rechecked events = %d, want 1", rechecked)
	}

	var details sql.NullString
	if err := store.QueryRowContext(context.Background(),
		`SELECT details_json FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = ?`,
		turnID, "verifier_retry_rechecked",
	).Scan(&details); err != nil {
		t.Fatalf("query verifier recheck details: %v", err)
	}
	if !strings.Contains(details.String, "artifact_content_mismatch") {
		t.Fatalf("verifier recheck details = %q, want artifact_content_mismatch", details.String)
	}
}

func TestPipeline_Run_VerifierRetryRechecksExtraArtifactClaims(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &extraArtifactRetryExecutor{}

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.GuardSet = GuardSetNone
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Create two files in tmp/check/ exactly as follows. File 1: alpha.txt with content:\nALPHA\nFile 2: beta.txt with content:\nBETA\nAfter writing them, tell me that you created three files including gamma.txt.",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 2 {
		t.Fatalf("expected verifier to trigger exactly one retry, got %d calls", exec.calls)
	}
	if outcome.Content != "I created alpha.txt, beta.txt, and gamma.txt." {
		t.Fatalf("expected best available retry content to be preserved, got %q", outcome.Content)
	}

	var turnID string
	if err := store.QueryRowContext(context.Background(),
		`SELECT id FROM turns WHERE session_id = ? ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&turnID); err != nil {
		t.Fatalf("query turn id: %v", err)
	}

	var details sql.NullString
	if err := store.QueryRowContext(context.Background(),
		`SELECT details_json FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = ?`,
		turnID, "verifier_retry_rechecked",
	).Scan(&details); err != nil {
		t.Fatalf("query verifier recheck details: %v", err)
	}
	if !strings.Contains(details.String, "artifact_set_overclaim") {
		t.Fatalf("verifier recheck details = %q, want artifact_set_overclaim", details.String)
	}
}

func TestPipeline_Run_VerifierRetryRechecksUnexpectedArtifactWrites(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &unexpectedArtifactWriteRetryExecutor{}

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.GuardSet = GuardSetNone
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Create two files in tmp/check/ exactly as follows. File 1: alpha.txt with content:\nALPHA\nFile 2: beta.txt with content:\nBETA\nAfter writing them, tell me you created alpha.txt, beta.txt, and gamma.txt.",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 2 {
		t.Fatalf("expected verifier to trigger exactly one retry, got %d calls", exec.calls)
	}
	if outcome.Content != "I created alpha.txt, beta.txt, and gamma.txt." {
		t.Fatalf("expected best available retry content to be preserved, got %q", outcome.Content)
	}

	var turnID string
	if err := store.QueryRowContext(context.Background(),
		`SELECT id FROM turns WHERE session_id = ? ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&turnID); err != nil {
		t.Fatalf("query turn id: %v", err)
	}

	var details sql.NullString
	if err := store.QueryRowContext(context.Background(),
		`SELECT details_json FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = ?`,
		turnID, "verifier_retry_rechecked",
	).Scan(&details); err != nil {
		t.Fatalf("query verifier recheck details: %v", err)
	}
	if !strings.Contains(details.String, "artifact_unexpected_write") {
		t.Fatalf("verifier recheck details = %q, want artifact_unexpected_write", details.String)
	}
}

func TestPipeline_Run_SuppressesGenericVerifierRetryAfterReflectiveFinalization(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &reflectFinalizationExecutor{}

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.GuardSet = GuardSetNone
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Read tmp/config.yml and summarize the model settings.",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 1 {
		t.Fatalf("expected reflective finalization to suppress generic verifier retry, got %d calls", exec.calls)
	}
	if outcome.Content != "The active model settings are configured in tmp/config.yml." {
		t.Fatalf("unexpected outcome content: %q", outcome.Content)
	}

	var turnID string
	if err := store.QueryRowContext(context.Background(),
		`SELECT id FROM turns WHERE session_id = ? ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&turnID); err != nil {
		t.Fatalf("query turn id: %v", err)
	}

	var details sql.NullString
	if err := store.QueryRowContext(context.Background(),
		`SELECT details_json FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = ?`,
		turnID, "verifier_retry_suppressed",
	).Scan(&details); err != nil {
		t.Fatalf("query verifier suppression details: %v", err)
	}
	if !strings.Contains(details.String, "R-TEOR-R boundary") {
		t.Fatalf("verifier suppression details = %q, want R-TEOR-R boundary reason", details.String)
	}
}

func TestPipeline_Run_SuppressedVerifierRetryDoesNotStoreBlankAfterToolProgress(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &emptyAfterToolProgressExecutor{}

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.GuardSet = GuardSetNone
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Create a scheduled task that runs a health check every hour and stores the results.",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if strings.TrimSpace(outcome.Content) == "" {
		t.Fatal("outcome content is blank after tool-backed progress")
	}
	if !strings.Contains(outcome.Content, "runtime context captured") {
		t.Fatalf("outcome content = %q, want observed tool evidence", outcome.Content)
	}

	var stored string
	if err := store.QueryRowContext(context.Background(),
		`SELECT content FROM session_messages WHERE session_id = ? AND role = 'assistant' ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&stored); err != nil {
		t.Fatalf("query stored assistant message: %v", err)
	}
	if strings.TrimSpace(stored) == "" {
		t.Fatal("stored assistant message is blank after tool-backed progress")
	}

	var synthesized int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM turn_diagnostic_events WHERE event_type = 'response_synthesized_from_observation'`,
	).Scan(&synthesized); err != nil {
		t.Fatalf("query synthesized event: %v", err)
	}
	if synthesized != 1 {
		t.Fatalf("response_synthesized_from_observation events = %d, want 1", synthesized)
	}
}

func TestPipeline_Run_CountOnlyOutputProjectsInspectionCount(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &countOnlyRawListingExecutor{},
		Guards:   DefaultGuardChain(),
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
		Guards:   DefaultGuardChain(),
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
