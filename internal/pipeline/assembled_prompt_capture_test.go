// Rule-14 instrumentation coverage for the assembled-prompt capture: the exact
// messages array sent to the LLM is persisted (bounded) per turn so a stale-line
// "history bleed" (e.g. a stale leaseback line carried in via raw history vs recall)
// can be byte-proven from recorded state after the fact. Pre-capture, only an INT
// message COUNT (request_messages) and an approx-token NUMBER were persisted —
// neither recorded the actual bytes, so the bleed was undiagnosable.
//
// The llm layer builds the capture at each attempt start, from the request actually sent
// (KOP-380; shape and bounds are tested in internal/llm). The pipeline's job is to persist it.
package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/pipeline/guards"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/testutil"
)

// TestRequestMessagesJSON_PersistsTheCaptureByteForByte flushes a capture through
// the existing storeTurnDiagnostics per-turn write and reads it back. Any change to
// the stored bytes would corrupt the evidence a bleed RCA reads.
func TestRequestMessagesJSON_PersistsTheCaptureByteForByte(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	dr := turndiag.NewTurnDiagnosticsRecorder("sess-bleed", "turn-bleed", "api")

	const capture = `{"messages":[{"role":"system","content":"You are a helpful assistant.","total_bytes":28},` +
		`{"role":"assistant","content":"The depot is transferring to Northgate under a leaseback arrangement.","total_bytes":70}],` +
		`"total_messages":2}`
	dr.SetSummaryField("request_messages_json", capture)
	pipe.storeTurnDiagnostics(context.Background(), dr)

	var captured string
	if err := store.QueryRowContext(context.Background(),
		`SELECT request_messages_json FROM turn_diagnostics WHERE turn_id = ?`, "turn-bleed",
	).Scan(&captured); err != nil {
		t.Fatalf("read request_messages_json: %v", err)
	}
	if captured != capture {
		t.Fatalf("persisted capture differs from the recorded one:\n got %q\nwant %q", captured, capture)
	}
}

// TestPipelineRun_PersistsRequestCountAndTokens is the no-regression assertion: a
// real standard-inference turn must still populate the request_messages COUNT and
// request_approx_tokens NUMBER that the pre-inference diagnostics record.
func TestPipelineRun_PersistsRequestCountAndTokens(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &sequencedExecutor{responses: []string{
		"Here is a concise response.",
	}}

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   guards.DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.TaskOperatingState = "test"
	cfg.GuardSet = guards.GuardSetNone

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Why do Go closures capture variables?",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}

	var requestMessages, requestApproxTokens int
	if err := store.QueryRowContext(context.Background(),
		`SELECT request_messages, request_approx_tokens FROM turn_diagnostics WHERE turn_id = ?`,
		outcome.TurnID,
	).Scan(&requestMessages, &requestApproxTokens); err != nil {
		t.Fatalf("read turn_diagnostics request fields: %v", err)
	}
	if requestMessages <= 0 {
		t.Fatalf("request_messages = %d, want > 0 (count regressed)", requestMessages)
	}
	if requestApproxTokens <= 0 {
		t.Fatalf("request_approx_tokens = %d, want > 0 (approx tokens regressed)", requestApproxTokens)
	}
}
