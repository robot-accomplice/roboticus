// Code organization: test file split from pipeline_run_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"database/sql"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/testutil"
)

// degradingRetryExecutor returns a longer first answer and a strictly shorter retry,
// both tripping the SAME artifact_content_mismatch (proof content never matches the
// requested "hello"). It models the v1.4.1 fidelity RCA shape: a retry that fixes
// nothing yet drops content. The pipeline must preserve the longer original.
type degradingRetryExecutor struct {
	calls int
}

func (e *degradingRetryExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	e.calls++
	switch e.calls {
	case 1:
		proof := agenttools.NewArtifactProof("workspace_file", "tmp/out.txt", "goodbye", false)
		session.AddToolResultWithMetadata("call-1", "write_file", proof.Output(), proof.Metadata(), false)
		session.AddAssistantMessage("I wrote tmp/out.txt containing exactly hello.", nil)
		return "I wrote tmp/out.txt containing exactly hello.", 1, nil
	default:
		proof := agenttools.NewArtifactProof("workspace_file", "tmp/out.txt", "still wrong", false)
		session.AddToolResultWithMetadata("call-2", "write_file", proof.Output(), proof.Metadata(), false)
		session.AddAssistantMessage("I wrote hello.", nil)
		return "I wrote hello.", 1, nil
	}
}

// TestPipeline_Run_VerifierRetryNoProgressPreservesLongerOriginal pins the v1.4.1
// fidelity preservation guarantee: a verifier retry that resolves none of the original
// issues AND is strictly shorter than the original dropped content without fixing
// anything, so the pipeline must keep the original rather than finalize the degraded
// re-roll (the 9300 -> 930 shape). Complements the artifact-correction tests, where a
// longer-or-equal retry is still taken.
func TestPipeline_Run_VerifierRetryNoProgressPreservesLongerOriginal(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &degradingRetryExecutor{}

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
		t.Fatalf("expected the longer original to be preserved over the shorter no-progress retry, got %q", outcome.Content)
	}

	var turnID string
	if err := store.QueryRowContext(context.Background(),
		`SELECT id FROM turns WHERE session_id = ? ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&turnID); err != nil {
		t.Fatalf("query turn id: %v", err)
	}

	var preserved int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = ?`,
		turnID, "verifier_retry_no_progress_preserved_original",
	).Scan(&preserved); err != nil {
		t.Fatalf("query preservation event: %v", err)
	}
	if preserved != 1 {
		t.Fatalf("verifier_retry_no_progress_preserved_original events = %d, want 1", preserved)
	}

	var details sql.NullString
	if err := store.QueryRowContext(context.Background(),
		`SELECT details_json FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = ?`,
		turnID, "verifier_retry_no_progress_preserved_original",
	).Scan(&details); err != nil {
		t.Fatalf("query preservation details: %v", err)
	}
	if details.String == "" {
		t.Fatal("expected preservation event to carry diagnostic details")
	}
}
