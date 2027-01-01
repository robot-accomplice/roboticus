package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/pipeline/guards"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/testutil"
)

func TestTerminalFailureRecommendations_CreditExhaustedUsesRouteEvidence(t *testing.T) {
	recs := TerminalFailureRecommendations(
		core.WrapError(core.ErrLLM, "all providers failed", core.NewError(core.ErrCreditExhausted, "insufficient credits")),
		turndiag.TurnDiagnosticSummary{FinalProvider: "openrouter", FinalModel: "openai/gpt-4o-mini"},
	)

	if len(recs) != 1 {
		t.Fatalf("recommendations = %d, want 1", len(recs))
	}
	rec := recs[0]
	if rec.Kind != "provider_funding" || rec.Subject != "openrouter/openai/gpt-4o-mini" {
		t.Fatalf("recommendation = %+v, want provider funding for routed model", rec)
	}
	if rec.UserExplanation == "" || rec.OperatorExplanation == "" {
		t.Fatalf("recommendation explanations must be populated: %+v", rec)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(rec.ApplyPayloadJSON), &payload); err != nil {
		t.Fatalf("apply payload is not JSON: %v", err)
	}
	if payload["action"] != "review_provider_billing" {
		t.Fatalf("payload action = %v, want review_provider_billing", payload["action"])
	}
}

func TestTerminalFailureRecommendations_NoModelConfiguredIncludesApplyPayload(t *testing.T) {
	recs := TerminalFailureRecommendations(
		core.WrapError(core.ErrLLM, "inference failed", core.NewError(core.ErrLLM, "no providers available")),
		turndiag.TurnDiagnosticSummary{},
	)

	if len(recs) != 1 {
		t.Fatalf("recommendations = %d, want 1", len(recs))
	}
	rec := recs[0]
	if rec.Kind != "model_configuration" || rec.ReasonCode != "no_model_configured" {
		t.Fatalf("recommendation = %+v, want model configuration", rec)
	}
	if rec.ApplyPayloadJSON == "" {
		t.Fatal("expected apply payload for model configuration recommendation")
	}
}

func TestTerminalFailureRecommendations_IgnoresUnknownFailure(t *testing.T) {
	recs := TerminalFailureRecommendations(errors.New("some unrelated failure"), turndiag.TurnDiagnosticSummary{})
	if len(recs) != 0 {
		t.Fatalf("recommendations = %+v, want none", recs)
	}
}

func TestTurnDiagnosticsRecorder_SummarySnapshotDoesNotMarkEventsFlushed(t *testing.T) {
	dr := turndiag.NewTurnDiagnosticsRecorder("s1", "t1", "telegram")
	dr.RecordEvent("turn_failed", "error", "operator", "user", nil)

	summary := dr.SummarySnapshot()
	if summary.TurnID != "t1" {
		t.Fatalf("snapshot turn = %q, want t1", summary.TurnID)
	}
	_, events, ok := dr.SnapshotForFlush("")
	if !ok {
		t.Fatal("expected dirty diagnostics after non-mutating summary snapshot")
	}
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
}

func TestStageInference_AttachesTerminalFailureRecommendations(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(), `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('sess-terminal-rec', 'agent-1', 'test')`); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	pipe := New(PipelineDeps{
		Store: store,
		Executor: &countingExecutor{
			failErr: core.WrapError(core.ErrLLM, "all providers failed", core.NewError(core.ErrCreditExhausted, "insufficient credits")),
		},
	})
	pc := &pipelineContext{
		cfg:     Config{InferenceMode: InferenceStandard, GuardSet: guards.GuardSetNone, ChannelLabel: "telegram"},
		tr:      trace.NewTraceRecorder(),
		dr:      turndiag.NewTurnDiagnosticsRecorder("sess-terminal-rec", "turn-terminal-rec", "telegram"),
		session: NewSession("sess-terminal-rec", "agent-1", "Duncan"),
		msgID:   "msg-terminal-rec",
		turnID:  "turn-terminal-rec",
		policy:  turnpolicy.TurnEnvelopePolicy{Weight: turnpolicy.TurnWeightStandard, AllowRetryExpansion: true},
	}
	pc.session.AddUserMessage("do something expensive")
	pc.dr.SetSummaryField("final_provider", "openrouter")
	pc.dr.SetSummaryField("final_model", "openai/gpt-4o-mini")

	_, err := pipe.stageInference(context.Background(), pc)
	if err == nil {
		t.Fatal("expected terminal inference error")
	}
	var terminal *TerminalFailure
	if !errors.As(err, &terminal) {
		t.Fatalf("err = %T %v, want TerminalFailure", err, err)
	}
	if !errors.Is(err, core.ErrCreditExhausted) {
		t.Fatalf("terminal failure should preserve credit category: %v", err)
	}
	if !strings.Contains(terminal.Summary.RecommendationsJSON, "provider_credit_exhausted") {
		t.Fatalf("terminal summary recommendations = %q, want credit recovery", terminal.Summary.RecommendationsJSON)
	}

	var recs []turndiag.TurnRecommendation
	if err := json.Unmarshal([]byte(terminal.Summary.RecommendationsJSON), &recs); err != nil {
		t.Fatalf("recommendations JSON invalid: %v", err)
	}
	if len(recs) != 1 || recs[0].Subject != "openrouter/openai/gpt-4o-mini" {
		t.Fatalf("recommendations = %+v, want routed credit recommendation", recs)
	}

	var persisted string
	if err := store.QueryRowContext(context.Background(),
		`SELECT content FROM session_messages WHERE session_id = 'sess-terminal-rec' AND role = 'assistant' ORDER BY created_at DESC LIMIT 1`,
	).Scan(&persisted); err != nil {
		t.Fatalf("query persisted terminal failure: %v", err)
	}
	if !strings.Contains(persisted, "out of credits") || strings.Contains(persisted, "pipeline failed") {
		t.Fatalf("persisted terminal failure = %q, want user-visible framework message", persisted)
	}
}
