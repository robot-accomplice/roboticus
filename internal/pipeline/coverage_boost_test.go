package pipeline

import (
	"kopos/internal/pipeline/guards"
	"kopos/internal/pipeline/trace"
	"testing"
)

// ---------------------------------------------------------------------------
// types_pipeline.go
// ---------------------------------------------------------------------------

func TestDefaultLoopConfig(t *testing.T) {
	lc := DefaultLoopConfig()
	if lc.MaxTurns != 10 { // Rust parity: 10 turns
		t.Errorf("MaxTurns = %d, want 10", lc.MaxTurns)
	}
	if lc.IdleThreshold != 3 {
		t.Errorf("IdleThreshold = %d, want 3", lc.IdleThreshold)
	}
	if lc.LoopWindow != 3 {
		t.Errorf("LoopWindow = %d, want 3", lc.LoopWindow)
	}
}

func TestToolDef_EstimateTokens(t *testing.T) {
	td := ToolDef{
		Name:           "search",     // 6 chars
		Description:    "Search web", // 10 chars
		ParametersJSON: `{"q":"s"}`,  // 9 chars => total 25 / 4 = 6
	}
	got := td.EstimateTokens()
	if got != 6 {
		t.Errorf("EstimateTokens() = %d, want 6", got)
	}
}

// ---------------------------------------------------------------------------
// trace.go — Annotate on nil span, Finish with active span, EndSpan no-op
// ---------------------------------------------------------------------------

func TestTraceRecorder_AnnotateNilSpan(t *testing.T) {
	tr := trace.NewTraceRecorder()

	// With no span open there is nothing to annotate, and the annotation must be DROPPED rather than
	// attached to whatever span opens next -- a note filed against the wrong span is worse for RCA
	// than a missing one, because it reads as evidence.
	tr.Annotate("key", "val")

	tr.BeginSpan("later")
	tr.EndSpan("ok")
	for _, sp := range tr.Finish("t1", "api").Stages {
		if _, found := sp.Metadata["key"]; found {
			t.Errorf("an annotation made with no span open was attached to %q: RCA would read it as evidence from that span", sp.Name)
		}
	}
}

func TestTraceRecorder_EndSpanNoOp(t *testing.T) {
	tr := trace.NewTraceRecorder()
	// No span active — EndSpan should not panic.
	tr.EndSpan("ok")
	pt := tr.Finish("t1", "test")
	if len(pt.Stages) != 0 {
		t.Errorf("expected 0 stages, got %d", len(pt.Stages))
	}
}

func TestTraceRecorder_FinishWithActiveSpan(t *testing.T) {
	tr := trace.NewTraceRecorder()
	tr.BeginSpan("active")
	tr.Annotate("foo", "bar")
	// Finish should auto-close the active span.
	pt := tr.Finish("t2", "api")
	if len(pt.Stages) != 1 {
		t.Fatalf("expected 1 stage, got %d", len(pt.Stages))
	}
	if pt.Stages[0].Name != "active" {
		t.Errorf("stage name = %q, want 'active'", pt.Stages[0].Name)
	}
	if pt.Stages[0].Outcome != "ok" {
		t.Errorf("outcome = %q, want 'ok'", pt.Stages[0].Outcome)
	}
	if pt.Stages[0].Metadata["foo"] != "bar" {
		t.Errorf("metadata missing foo annotation")
	}
}

// ---------------------------------------------------------------------------
// guard_registry.go — Chain with different presets
// ---------------------------------------------------------------------------

func TestGuardRegistry_ChainNone(t *testing.T) {
	r := guards.NewDefaultGuardRegistry()
	chain := r.Chain(guards.GuardSetNone)
	if chain.Len() != 0 {
		t.Errorf("GuardSetNone chain should be empty, got %d", chain.Len())
	}
}

func TestGuardRegistry_ChainStream(t *testing.T) {
	r := guards.NewDefaultGuardRegistry()
	chain := r.Chain(guards.GuardSetStream)
	if chain.Len() == 0 {
		t.Error("GuardSetStream chain should have guards")
	}
}

func TestGuardRegistry_ChainUnknown(t *testing.T) {
	r := guards.NewDefaultGuardRegistry()
	chain := r.Chain(guards.GuardSetPreset(99))
	if chain.Len() != 0 {
		t.Errorf("unknown preset should return empty chain, got %d", chain.Len())
	}
}

// ---------------------------------------------------------------------------
// guards_config_protection.go — Name coverage
// ---------------------------------------------------------------------------

func TestConfigProtectionGuard_Name(t *testing.T) {
	g := &guards.ConfigProtectionGuard{}
	if g.Name() != "config_protection" {
		t.Errorf("Name() = %q", g.Name())
	}
}

// ---------------------------------------------------------------------------
// guards_financial_truth.go — Name coverage
// ---------------------------------------------------------------------------

func TestFinancialActionTruthGuard_Name(t *testing.T) {
	g := &guards.FinancialActionTruthGuard{}
	if g.Name() != "financial_action_truth" {
		t.Errorf("Name() = %q", g.Name())
	}
}

// ---------------------------------------------------------------------------
// guard_context.go — ApplyFullWithContext edge cases
// ---------------------------------------------------------------------------

func TestApplyFullWithContext_NilContextCoverage(t *testing.T) {
	// Covers the basic guard path when ctx is nil (guards fall back to Check).
	chain := guards.NewGuardChain(guards.NewSystemPromptLeakGuard())
	result := chain.ApplyFullWithContext("hello world", nil)
	if result.Content != "hello world" {
		t.Errorf("content should pass through, got %q", result.Content)
	}
}
