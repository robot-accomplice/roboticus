// Code organization: test file split from behavioral_fitness_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"encoding/json"
	"testing"

	"roboticus/internal/pipeline/trace"
	"roboticus/internal/testutil"
)

func TestFitness_ReactTraceRoundTrip(t *testing.T) {
	rt := NewReactTrace()
	rt.RecordStep(ReactStep{Kind: StepToolCall, Name: "web_search", DurationMs: 120, Success: true, Source: ToolSource{Kind: "builtin"}})
	rt.RecordStep(ReactStep{Kind: StepLLMCall, Name: "gpt-4", DurationMs: 500, Success: true})
	rt.RecordStep(ReactStep{Kind: StepGuardCheck, Name: "empty_response", DurationMs: 1, Success: true})
	rt.Finish()

	// JSON round-trip.
	jsonStr := rt.JSON()
	if jsonStr == "" {
		t.Fatal("ReactTrace.JSON() should not be empty")
	}

	var decoded ReactTrace
	if err := json.Unmarshal([]byte(jsonStr), &decoded); err != nil {
		t.Fatalf("JSON unmarshal: %v", err)
	}
	if len(decoded.Steps) != 3 {
		t.Errorf("got %d steps, want 3", len(decoded.Steps))
	}
	if decoded.Steps[0].Name != "web_search" {
		t.Errorf("step[0].Name = %q, want 'web_search'", decoded.Steps[0].Name)
	}
	if decoded.Steps[0].Source.Kind != "builtin" {
		t.Errorf("step[0].Source.Kind = %q, want 'builtin'", decoded.Steps[0].Source.Kind)
	}
}

// ── InferenceParams Round-Trip Fitness Test ───────────────────────────────

func TestFitness_InferenceParamsRoundTrip(t *testing.T) {
	params := &trace.InferenceParams{
		ModelRequested:  "gpt-4",
		ModelActual:     "gpt-4-turbo",
		Provider:        "openai",
		Escalated:       true,
		TokensIn:        1500,
		TokensOut:       800,
		ReactTurns:      3,
		GuardViolations: []string{"empty_response", "repetition"},
		GuardRetried:    true,
	}

	jsonStr := params.JSON()
	decoded, err := trace.ParseInferenceParams(jsonStr)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	if decoded.ModelRequested != params.ModelRequested {
		t.Errorf("ModelRequested = %q, want %q", decoded.ModelRequested, params.ModelRequested)
	}
	if decoded.ModelActual != params.ModelActual {
		t.Errorf("ModelActual = %q, want %q", decoded.ModelActual, params.ModelActual)
	}
	if decoded.Escalated != params.Escalated {
		t.Errorf("Escalated = %v, want %v", decoded.Escalated, params.Escalated)
	}
	if decoded.TokensIn != params.TokensIn {
		t.Errorf("TokensIn = %d, want %d", decoded.TokensIn, params.TokensIn)
	}
	if decoded.ReactTurns != params.ReactTurns {
		t.Errorf("ReactTurns = %d, want %d", decoded.ReactTurns, params.ReactTurns)
	}
	if len(decoded.GuardViolations) != 2 {
		t.Errorf("GuardViolations len = %d, want 2", len(decoded.GuardViolations))
	}
	if !decoded.GuardRetried {
		t.Error("GuardRetried should be true")
	}
}

func TestFitness_InferenceParamsNilSafety(t *testing.T) {
	// Nil params should produce empty string.
	var nilParams *trace.InferenceParams
	if nilParams.JSON() != "" {
		t.Error("nil InferenceParams.JSON() should be empty")
	}

	// Empty string should parse to nil.
	parsed, err := trace.ParseInferenceParams("")
	if err != nil {
		t.Errorf("empty string should not error: %v", err)
	}
	if parsed != nil {
		t.Error("empty string should parse to nil")
	}
}

// ── Cache Hit Session Persistence Fitness Test ──────────────────────────
//
// Regression: cache hit path returned without storing the assistant response
// in session_messages, breaking context continuity on subsequent turns.
// The model would lose the cached exchange from its history, causing
// response looping and context drift.

func TestFitness_PersonalityReinforcementOnEarlyTurns(t *testing.T) {
	store := testutil.TempStore(t)

	// Use a stub retriever that always returns empty (simulating cold start).
	pipe := New(PipelineDeps{
		Store:     store,
		Executor:  &stubExecutor{response: "Personality reinforcement fitness test response with character-appropriate content"},
		Retriever: &stubRetriever{result: ""},
		BGWorker:  testutil.BGWorker(t, 4),
	})

	cfg := PresetAPI()
	outcome, err := RunPipeline(context.Background(), pipe, cfg, Input{
		Content: "What kind of assistant are you?",
		AgentID: "default",
	})
	if err != nil {
		t.Fatalf("RunPipeline: %v", err)
	}

	// Check trace for personality_boost annotation.
	pt := extractFullTrace(t, store, outcome.SessionID)
	spans := extractSpans(t, pt.StagesJSON)
	memSpan := findSpan(spans, "memory_retrieval")
	if memSpan == nil {
		t.Fatal("missing memory_retrieval span")
	}
	if !hasAnnotation(memSpan, "personality_boost") {
		t.Error("early turn with empty memory should annotate personality_boost=true")
	}
}

func TestFitness_PersonalityReinforcementNotOnLaterTurns(t *testing.T) {
	store := testutil.TempStore(t)

	// Stub retriever that returns actual memory content (simulating established session).
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "Later turn fitness test response that should not trigger personality reinforcement"},
		Retriever: &stubRetriever{
			result: "[Working Memory]\nUser prefers concise responses.\n---\n[Episodic]\nPrevious discussion about pipeline architecture.",
		},
		BGWorker: testutil.BGWorker(t, 4),
	})

	cfg := PresetAPI()
	outcome, err := RunPipeline(context.Background(), pipe, cfg, Input{
		Content: "Tell me more about that",
		AgentID: "default",
	})
	if err != nil {
		t.Fatalf("RunPipeline: %v", err)
	}

	// When memory IS available, personality boost should NOT fire.
	pt := extractFullTrace(t, store, outcome.SessionID)
	spans := extractSpans(t, pt.StagesJSON)
	memSpan := findSpan(spans, "memory_retrieval")
	if memSpan == nil {
		t.Fatal("missing memory_retrieval span")
	}
	if hasAnnotation(memSpan, "personality_boost") {
		t.Error("personality_boost should NOT fire when memory retrieval returns content")
	}
}

func TestFitness_PersonalityReinforcementNotForSubagents(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sub_agents (id, name, model, role, enabled) VALUES ('sa-1', 'automation_scripting', 'auto', 'subagent', 1)`); err != nil {
		t.Fatalf("seed sub_agents: %v", err)
	}

	pipe := New(PipelineDeps{
		Store:     store,
		Executor:  &stubExecutor{response: "Subagent execution response"},
		Retriever: &stubRetriever{result: ""},
		BGWorker:  testutil.BGWorker(t, 4),
	})

	cfg := PresetAPI()
	outcome, err := RunPipeline(context.Background(), pipe, cfg, Input{
		Content: "Why did the delegated task fail?",
		AgentID: "automation_scripting",
	})
	if err != nil {
		t.Fatalf("RunPipeline: %v", err)
	}

	pt := extractFullTrace(t, store, outcome.SessionID)
	spans := extractSpans(t, pt.StagesJSON)
	memSpan := findSpan(spans, "memory_retrieval")
	if memSpan != nil && hasAnnotation(memSpan, "personality_boost") {
		t.Error("subagent sessions should not receive personality_boost")
	}
}

// ── Pipeline Trace Persistence Fitness Test ───────────────────────────────
//
// Verify that the pipeline actually persists traces to the DB on every run.

func TestFitness_EveryRunPersistsTrace(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "Trace persistence fitness test ensuring every pipeline run writes to pipeline_traces table"},
		BGWorker: testutil.BGWorker(t, 4),
	})

	// Count traces before.
	var countBefore int
	_ = store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM pipeline_traces`).Scan(&countBefore)

	// Run pipeline.
	_, err := RunPipeline(context.Background(), pipe, PresetAPI(), Input{
		Content: "trace persistence test",
		AgentID: "default",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Count traces after.
	var countAfter int
	_ = store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM pipeline_traces`).Scan(&countAfter)

	if countAfter <= countBefore {
		t.Errorf("pipeline trace count did not increase: before=%d, after=%d", countBefore, countAfter)
	}
}
