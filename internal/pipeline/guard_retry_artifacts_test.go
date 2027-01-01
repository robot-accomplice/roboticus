package pipeline

import (
	"context"
	"encoding/json"
	"testing"

	"roboticus/internal/pipeline/guards"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

type retryAwareExecutor struct {
	calls int
}

func (e *retryAwareExecutor) RunLoop(_ context.Context, sess *session.Session) (string, int, error) {
	e.calls++
	if e.calls == 1 {
		return "draft", 1, nil
	}
	sess.AddToolResult("call-1", "fixer", "applied fix", false)
	return "The fixer tool result is available, and the revised answer is ready.", 1, nil
}

type fixerContextGuard struct{}

func (g *fixerContextGuard) Name() string { return "fixer_context" }

func (g *fixerContextGuard) Check(content string) guards.GuardResult {
	return guards.GuardResult{Passed: true, Content: content}
}

func (g *fixerContextGuard) CheckWithContext(content string, ctx *guards.GuardContext) guards.GuardResult {
	hasFixer := ctx != nil && ctx.HasToolResult("fixer")
	switch {
	case content == "draft" && !hasFixer:
		return guards.GuardResult{
			Passed:  false,
			Retry:   true,
			Reason:  "missing fixer evidence",
			Verdict: guards.GuardRetryRequested,
		}
	case content == "The fixer tool result is available, and the revised answer is ready." && !hasFixer:
		return guards.GuardResult{
			Passed:  false,
			Content: "blocked without fixer",
			Reason:  "missing fixer evidence",
		}
	default:
		return guards.GuardResult{Passed: true, Content: content}
	}
}

type rewriteTrackingGuard struct{}

func (g *rewriteTrackingGuard) Name() string { return "rewrite_tracking" }

func (g *rewriteTrackingGuard) Check(content string) guards.GuardResult {
	if content == "raw" {
		return guards.GuardResult{
			Passed:  false,
			Content: "clean",
			Reason:  "rewrote raw content",
		}
	}
	return guards.GuardResult{Passed: true, Content: content}
}

type staticExecutor struct {
	content string
}

func (e *staticExecutor) RunLoop(_ context.Context, _ *session.Session) (string, int, error) {
	return e.content, 1, nil
}

type promptEchoContextGuard struct{}

func (g *promptEchoContextGuard) Name() string { return "prompt_echo_context" }

func (g *promptEchoContextGuard) Check(content string) guards.GuardResult {
	return guards.GuardResult{Passed: true, Content: content}
}

func (g *promptEchoContextGuard) CheckWithContext(content string, ctx *guards.GuardContext) guards.GuardResult {
	if ctx != nil && (ctx.UserPrompt == "context please" || ctx.UserPrompt == "please summarize the project architecture document in detail") {
		return guards.GuardResult{
			Passed:  false,
			Content: "context-aware rewrite",
			Reason:  "used session-derived user prompt",
		}
	}
	return guards.GuardResult{Passed: true, Content: content}
}

func TestStandardInference_GuardRetryUsesFreshContext(t *testing.T) {
	store := testutil.TempStore(t)
	executor := &retryAwareExecutor{}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: executor,
		Guards:   guards.NewGuardChain(&fixerContextGuard{}),
		BGWorker: testutil.BGWorker(t, 4),
	})

	cfg := PresetAPI()
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false

	outcome, err := RunPipeline(context.Background(), pipe, cfg, Input{
		Content:   "say hello",
		AgentID:   "agent-1",
		AgentName: "TestBot",
	})
	if err != nil {
		t.Fatalf("RunPipeline: %v", err)
	}
	if executor.calls != 2 {
		t.Fatalf("executor calls = %d, want 2", executor.calls)
	}
	want := "The fixer tool result is available, and the revised answer is ready."
	if outcome.Content != want {
		t.Fatalf("outcome.Content = %q, want %q", outcome.Content, want)
	}

	pt := extractFullTrace(t, store, outcome.SessionID)
	if pt.InferenceParams == nil {
		t.Fatal("InferenceParams = nil, want recorded guard metadata")
	}
	params, err := trace.ParseInferenceParams(*pt.InferenceParams)
	if err != nil {
		t.Fatalf("ParseInferenceParams: %v", err)
	}
	if params == nil || !params.GuardRetried {
		t.Fatalf("GuardRetried = %v, want true", params != nil && params.GuardRetried)
	}
	if len(params.GuardViolations) != 0 {
		t.Fatalf("GuardViolations = %v, want none after successful retry", params.GuardViolations)
	}
}

func TestStandardInference_InferenceParamsCaptureAppliedGuardViolations(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &staticExecutor{content: "raw"},
		Guards:   guards.NewGuardChain(&rewriteTrackingGuard{}),
		BGWorker: testutil.BGWorker(t, 4),
	})

	cfg := PresetAPI()
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false

	outcome, err := RunPipeline(context.Background(), pipe, cfg, Input{
		Content:   "rewrite this",
		AgentID:   "agent-1",
		AgentName: "TestBot",
	})
	if err != nil {
		t.Fatalf("RunPipeline: %v", err)
	}
	if outcome.Content != "clean" {
		t.Fatalf("outcome.Content = %q, want clean", outcome.Content)
	}

	pt := extractFullTrace(t, store, outcome.SessionID)
	if pt.InferenceParams == nil {
		t.Fatal("InferenceParams = nil, want recorded guard metadata")
	}
	params, err := trace.ParseInferenceParams(*pt.InferenceParams)
	if err != nil {
		t.Fatalf("ParseInferenceParams: %v", err)
	}
	if params == nil {
		t.Fatal("ParseInferenceParams returned nil")
	}
	if params.GuardRetried {
		t.Fatal("GuardRetried = true, want false")
	}
	if len(params.GuardViolations) != 1 || params.GuardViolations[0] != "rewrite_tracking" {
		t.Fatalf("GuardViolations = %v, want [rewrite_tracking]", params.GuardViolations)
	}

	var turnID string
	if err := store.QueryRowContext(context.Background(),
		`SELECT id FROM turns WHERE session_id = ? ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&turnID); err != nil {
		t.Fatalf("query turn id: %v", err)
	}
	var detailsJSON string
	if err := store.QueryRowContext(context.Background(),
		`SELECT COALESCE(details_json, '')
		   FROM turn_diagnostic_events
		  WHERE turn_id = ? AND event_type = 'guard_contract_evaluated'
		  ORDER BY seq DESC LIMIT 1`, turnID,
	).Scan(&detailsJSON); err != nil {
		t.Fatalf("query guard contract event: %v", err)
	}
	var details map[string]any
	if err := json.Unmarshal([]byte(detailsJSON), &details); err != nil {
		t.Fatalf("unmarshal guard contract details: %v", err)
	}
	rawEvents, ok := details["contract_events"].([]any)
	if !ok || len(rawEvents) != 1 {
		t.Fatalf("contract_events = %#v, want one event", details["contract_events"])
	}
	event, ok := rawEvents[0].(map[string]any)
	if !ok {
		t.Fatalf("contract event type = %T, want object", rawEvents[0])
	}
	if event["contract_id"] != "rewrite_tracking" {
		t.Fatalf("contract_id = %v, want rewrite_tracking", event["contract_id"])
	}
	if event["recovery_action"] != "rewrite" {
		t.Fatalf("recovery_action = %v, want rewrite", event["recovery_action"])
	}
}

func TestGuardOutcome_UsesContextualGuardsWhenSessionAvailable(t *testing.T) {
	sess := session.New("s1", "agent-1", "TestBot")
	sess.AddUserMessage("context please")

	pipe := &Pipeline{guards: guards.NewSource(guards.NewGuardChain(&promptEchoContextGuard{}))}
	outcome := &Outcome{Content: "original"}
	result := pipe.guardOutcome(&pipelineContext{cfg: Config{GuardSet: guards.GuardSetFull}, session: sess}, outcome)
	if result == nil {
		t.Fatal("result = nil")
	}
	if result.Content != "context-aware rewrite" {
		t.Fatalf("result.Content = %q, want context-aware rewrite", result.Content)
	}
}

// TestGuardOutcome_RecordsContentRewriteForFidelityRCA locks the Rule-14
// answer-fidelity instrumentation: when the guard chain rewrites a direct-path
// answer, a guard_content_rewrite event is recorded with content_head before/
// after, so a guard-overwrite of a CORRECT model answer is provable from
// recorded state instead of being shipped silently.
func TestGuardOutcome_RecordsContentRewriteForFidelityRCA(t *testing.T) {
	sess := session.New("s1", "agent-1", "TestBot")
	sess.AddUserMessage("context please")

	pipe := &Pipeline{guards: guards.NewSource(guards.NewGuardChain(&promptEchoContextGuard{}))}
	dr := turndiag.NewTurnDiagnosticsRecorder("s1", "t1", "api")
	outcome := &Outcome{Content: "original correct answer"}

	pipe.guardOutcome(&pipelineContext{cfg: Config{GuardSet: guards.GuardSetFull}, session: sess, dr: dr}, outcome)

	_, events := dr.Finish("")
	var ev *turndiag.TurnDiagnosticEvent
	for i := range events {
		if events[i].Type == "guard_content_rewrite" {
			ev = &events[i]
			break
		}
	}
	if ev == nil {
		t.Fatal("guard rewrote the direct-path answer but no guard_content_rewrite event was recorded (answer-fidelity RCA blind)")
	}
	if ev.Details["content_head_before"] == nil || ev.Details["content_head_after"] == nil {
		t.Fatalf("guard_content_rewrite missing content_head before/after: %+v", ev.Details)
	}
	if ev.Details["content_head_before"] == ev.Details["content_head_after"] {
		t.Fatal("content_head before/after identical despite a rewrite")
	}
}
