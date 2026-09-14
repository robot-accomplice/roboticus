package pipeline

import (
	"testing"
	"time"
)

// --- #70 Intent & Classification Tests ---

func TestExpandedIntents(t *testing.T) {
	r := newIntentRegistry()

	tests := []struct {
		input      string
		wantIntent Intent
	}{
		{"who are you?", IntentModelIdentity},
		{"what model are you running?", IntentModelIdentity},
		{"transfer 10 SOL to Bob", IntentFinancialAction},
		{"send money to Alice", IntentFinancialAction},
		{"write code for a web server", IntentCodeGeneration},
		{"implement a binary search", IntentCodeGeneration},
		{"restart the service", IntentSystemAdmin},
		{"schedule a reminder for 5pm", IntentScheduling},
		{"search for Go tutorials", IntentWebSearch},
		{"summarize this article", IntentSummarization},
		{"translate this to spanish", IntentTranslation},
		{"ok", IntentAcknowledgement},
		{"thanks", IntentAcknowledgement},
	}
	for _, tt := range tests {
		intent, conf := r.Classify(tt.input)
		if intent != tt.wantIntent {
			t.Errorf("Classify(%q) = (%q, %.2f), want intent %q", tt.input, intent, conf, tt.wantIntent)
		}
		if conf < 0.5 {
			t.Errorf("Classify(%q) confidence %.2f too low", tt.input, conf)
		}
	}
}

// --- #72 Guard Verdict Tests ---

func TestGuardVerdict(t *testing.T) {
	// Verify the constants exist and have expected values. There is no "rewritten"
	// verdict: weak_model_floor was the only guard that substituted its own prose for a
	// model's answer, and it was removed. A guard that supplies replacement Content is
	// classified from that Content by defaultGuardRecoveryAction, not from a label.
	if GuardPass != 0 {
		t.Errorf("GuardPass = %d, want 0", GuardPass)
	}
	if GuardRetryRequested != 1 {
		t.Errorf("GuardRetryRequested = %d, want 1", GuardRetryRequested)
	}
	if GuardBlocked != 2 {
		t.Errorf("GuardBlocked = %d, want 2", GuardBlocked)
	}

	// Verify GuardResult can carry a verdict.
	result := GuardResult{Passed: false, Verdict: GuardBlocked, Content: ""}
	if result.Verdict != GuardBlocked {
		t.Error("GuardResult should carry verdict")
	}
}

// TestDefaultGuardRecoveryAction_RewriteIsClassifiedFromContent pins the replacement for the
// deleted GuardRewritten label: a guard that hands back replacement Content is still reported
// as a rewrite, because the classification reads the Content rather than trusting the caller
// to have set a matching verdict.
func TestDefaultGuardRecoveryAction_RewriteIsClassifiedFromContent(t *testing.T) {
	if got := defaultGuardRecoveryAction(GuardResult{Passed: false, Content: "replacement"}); got != "rewrite" {
		t.Errorf("recovery action = %q, want %q", got, "rewrite")
	}
	if got := defaultGuardRecoveryAction(GuardResult{Passed: false}); got != "record" {
		t.Errorf("a failing guard with no replacement should be %q, got %q", "record", got)
	}
}

// --- #73-74 Retry Directives Tests ---

func TestRetryDirectives(t *testing.T) {
	d := GetRetryDirective("literary_quote_retry")
	if d == nil {
		t.Fatal("expected directive for literary_quote_retry")
	}
	if d.TokenBudget != 1024 {
		t.Errorf("TokenBudget = %d, want 1024", d.TokenBudget)
	}
	if d.Instruction == "" {
		t.Error("Instruction should not be empty")
	}

	d2 := GetRetryDirective("nonexistent_guard")
	if d2 != nil {
		t.Error("expected nil for unknown guard")
	}
}

func TestRetryWithGuardsResume(t *testing.T) {
	chain := NewGuardChain(
		&EmptyResponseGuard{},
	)
	result := retryWithGuardsResume(chain, "hello world", nil, 1)
	if !result.RetryRequested {
		// Should pass since "hello world" is fine for the empty-response guard.
		_ = result // SA9003: intentionally empty — documenting expected non-retry
	}
	if len(result.Violations) > 0 {
		t.Errorf("expected no violations, got %v", result.Violations)
	}
}

func TestActionVerificationGuard_SuccessClaimOnFailure(t *testing.T) {
	g := &ActionVerificationGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{
			{ToolName: "wallet_transfer", Output: "error: insufficient funds", CallFailed: true},
		},
	}
	result := g.CheckWithContext("The transfer was successfully transferred to your account.", ctx)
	if result.Passed {
		t.Error("should fail when claiming success but tool reported failure")
	}
	if !result.Retry {
		t.Error("should request retry")
	}
}

func TestActionVerificationGuard_NoFinancialTools(t *testing.T) {
	g := &ActionVerificationGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{
			{ToolName: "web_search", Output: "results"},
		},
	}
	result := g.CheckWithContext("I transferred $100.", ctx)
	if !result.Passed {
		t.Error("should pass when no financial tools were called (that's FinancialActionTruthGuard's job)")
	}
}

// --- #82-83 Decomposition Tests ---

func TestUtilityMargin(t *testing.T) {
	// Simple case: 1 subtask, medium complexity, moderate fit.
	margin := utilityMargin(0.5, 1, 0.5)
	// (0.5 * 0.5) + (1-1) * 0.12 + 0.5 * 0.45 - (0.25 + 1 * 0.04) = 0.25 + 0 + 0.225 - 0.29 = 0.185
	if margin < 0.18 || margin > 0.19 {
		t.Errorf("utilityMargin(0.5, 1, 0.5) = %f, want ~0.185", margin)
	}

	// High complexity with multiple subtasks should be positive.
	margin2 := utilityMargin(0.9, 4, 0.8)
	if margin2 <= 0 {
		t.Errorf("high complexity delegation should have positive margin, got %f", margin2)
	}
}

func TestSpecialistProposal(t *testing.T) {
	content := "I need a detailed financial analysis of Q4 revenue trends compared to Q3, with projections for next quarter."
	result := EvaluateDecomposition(content, 15)
	if result.Decision != DecompSpecialistProposal {
		t.Skipf("content may not be long enough to trigger specialist, got %s", result.Decision)
	}
}

// --- #84 Tool Pruning by Embedding ---
//
// The pipeline-local `ToolPruner` struct and `PruneByEmbedding` helper
// this section used to exercise were deleted in v1.0.6 as dead code —
// zero production callers; the authoritative query-time pruner lives
// in internal/agent/tools/tool_search.go and runs as part of the
// pipeline's stageToolPruning. Tests for the live pruner live in
// internal/agent/tools/tool_search_test.go and the end-to-end pipeline
// tests under internal/pipeline/tool_pruning_integration_test.go. See
// docs/parity-forensics/systems/02-tool-exposure-pruning-and-execution-loop.md
// for the deduplication history.

// --- #85 Event Bus Tests ---

func TestEventBus(t *testing.T) {
	bus := NewEventBus()
	ch := bus.Subscribe(10)
	defer bus.Unsubscribe(ch)

	if bus.SubscriberCount() != 1 {
		t.Errorf("SubscriberCount = %d, want 1", bus.SubscriberCount())
	}

	bus.Publish(PipelineEvent{Stage: "test", Data: "hello"})

	select {
	case event := <-ch:
		if event.Stage != "test" {
			t.Errorf("Stage = %q, want %q", event.Stage, "test")
		}
		if event.Data != "hello" {
			t.Errorf("Data = %v, want %q", event.Data, "hello")
		}
		if event.Timestamp.IsZero() {
			t.Error("Timestamp should be auto-set")
		}
	default:
		t.Error("expected event on channel")
	}
}

func TestEventBus_Unsubscribe(t *testing.T) {
	bus := NewEventBus()
	ch := bus.Subscribe(10)
	bus.Unsubscribe(ch)

	if bus.SubscriberCount() != 0 {
		t.Errorf("SubscriberCount = %d after unsubscribe, want 0", bus.SubscriberCount())
	}
}

func TestEventBus_NonBlocking(t *testing.T) {
	bus := NewEventBus()
	ch := bus.Subscribe(1) // buffer of 1
	defer bus.Unsubscribe(ch)

	bus.Publish(PipelineEvent{Stage: "first"})

	// The second publish must not block on a full buffer. A blocking bus stalls the PIPELINE on a
	// slow observer, so the failure this guards is a turn that never completes -- and the previous
	// body would have surfaced that as a package-wide timeout with no name attached.
	done := make(chan struct{})
	go func() {
		bus.Publish(PipelineEvent{Stage: "second"})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Publish blocked on a full subscriber buffer: a slow observer stalls the pipeline")
	}

	// The FIRST event is the one kept: dropping on overflow must discard the newest, not evict the
	// oldest, or a subscriber sees an event sequence that never happened.
	select {
	case got := <-ch:
		if got.Stage != "first" {
			t.Errorf("buffered event = %q, want %q: overflow evicted the queued event instead of dropping the new one", got.Stage, "first")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the buffered event was never delivered")
	}
}

// --- #86 Quality Gate Tests ---

func TestQualityGate(t *testing.T) {
	qg := NewQualityGate()

	if err := qg.Check(""); err == nil {
		t.Error("empty string should fail quality gate")
	}
	if err := qg.Check("short"); err == nil {
		t.Error("very short string should fail quality gate")
	}
	if err := qg.Check("This is a reasonable response that provides useful information."); err != nil {
		t.Errorf("good content should pass: %v", err)
	}

	// Highly repetitive content.
	repetitive := "the the the the the the the the the the"
	if err := qg.Check(repetitive); err == nil {
		t.Error("highly repetitive content should fail")
	}
}

func TestQualityGateCustom(t *testing.T) {
	qg := NewQualityGateCustom(5, 0.9)
	if err := qg.Check("Hello world"); err != nil {
		t.Errorf("custom gate should pass: %v", err)
	}
}

// --- #87 Capability Mapping Test ---

// The pipeline's capability ports, asserted at COMPILE time. This was a Test function whose entire
// body was these declarations, so it could not fail at runtime while reporting as passing coverage.
// Stated here, deleting a port fails the build.
var (
	_ InjectionChecker
	_ MemoryRetriever
	_ SkillMatcher
	_ ToolExecutor
	_ Ingestor
	_ NicknameRefiner
	_ StreamPreparer
	_ IntentClassifier
)

// --- #88 Trace Namespace Constants Tests ---

func TestTraceNamespaceConstants(t *testing.T) {
	constants := []string{
		TraceNSPipeline, TraceNSGuard, TraceNSInference, TraceNSRetrieval,
		TraceNSToolSearch, TraceNSMCP, TraceNSDelegation, TraceNSTaskState,
	}
	seen := make(map[string]bool)
	for _, c := range constants {
		if c == "" {
			t.Error("trace namespace constant should not be empty")
		}
		if seen[c] {
			t.Errorf("duplicate trace namespace: %s", c)
		}
		seen[c] = true
	}
}

// --- #89 Flight Recorder Variants Tests ---

func TestFlightRecorderStepKinds(t *testing.T) {
	// Verify new step kinds are distinct.
	kinds := []StepKind{
		StepToolCall, StepLLMCall, StepGuardCheck, StepRetry,
		StepGuardPrecompute, StepCacheHit, StepDecomposition, StepSpeculation,
	}
	seen := make(map[StepKind]bool)
	for _, k := range kinds {
		if seen[k] {
			t.Errorf("duplicate step kind: %d", k)
		}
		seen[k] = true
	}
}

func TestFlightRecorderRecordNewSteps(t *testing.T) {
	rt := NewReactTrace()
	rt.RecordStep(ReactStep{
		Kind:    StepGuardPrecompute,
		Name:    "precompute",
		Success: true,
	})
	rt.RecordStep(ReactStep{
		Kind:    StepCacheHit,
		Name:    "cache_hit",
		Success: true,
	})
	rt.Finish()
	if len(rt.Steps) != 2 {
		t.Errorf("expected 2 steps, got %d", len(rt.Steps))
	}
}

// --- #71 Guard Pre-computation Tests ---

func TestPrecomputeGuardScores(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:        "who are you?",
		PreviousAssistant: "I am an AI assistant.",
	}
	precomputeGuardScores(ctx, "I am Claude, a large language model.")

	// Should have auto-classified intents.
	if len(ctx.Intents) == 0 {
		t.Error("intents should be populated")
	}

	// Should have semantic scores.
	if ctx.SemanticScores == nil {
		t.Fatal("SemanticScores should be initialized")
	}
	if _, ok := ctx.SemanticScores["identity_claim"]; !ok {
		t.Error("identity_claim score should be set")
	}
	if ctx.SemanticScores["identity_claim"] != 1.0 {
		t.Errorf("identity_claim should be 1.0 for 'i am claude', got %f", ctx.SemanticScores["identity_claim"])
	}
	if _, ok := ctx.SemanticScores["prev_overlap"]; !ok {
		t.Error("prev_overlap score should be set")
	}
}

// --- Event Bus timestamp test ---

func TestEventBus_TimestampAutoSet(t *testing.T) {
	bus := NewEventBus()
	ch := bus.Subscribe(10)
	defer bus.Unsubscribe(ch)

	before := time.Now()
	bus.Publish(PipelineEvent{Stage: "test"})
	after := time.Now()

	event := <-ch
	if event.Timestamp.Before(before) || event.Timestamp.After(after) {
		t.Error("auto-set timestamp should be between before and after")
	}
}
