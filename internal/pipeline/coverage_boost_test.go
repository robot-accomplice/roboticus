package pipeline

import (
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
// normalization.go — NormalizationPattern.String() and intToStr coverage
// ---------------------------------------------------------------------------

func TestNormalizationPattern_String(t *testing.T) {
	tests := []struct {
		p    NormalizationPattern
		want string
	}{
		{PatternNone, "none"},
		{PatternMalformedToolCall, "malformed_tool_call"},
		{PatternNarratedToolUse, "narrated_tool_use"},
		{PatternEmptyAction, "empty_action"},
	}
	for _, tt := range tests {
		if got := tt.p.String(); got != tt.want {
			t.Errorf("NormalizationPattern(%d).String() = %q, want %q", tt.p, got, tt.want)
		}
	}
}

func TestIntToStr(t *testing.T) {
	tests := []struct {
		n    int
		want string
	}{
		{0, "0"},
		{1, "1"},
		{9, "9"},
		{10, "10"},
		{42, "42"},
		{100, "100"},
		{999, "999"},
	}
	for _, tt := range tests {
		if got := intToStr(tt.n); got != tt.want {
			t.Errorf("intToStr(%d) = %q, want %q", tt.n, got, tt.want)
		}
	}
}

func TestNormalizationRetryPrompt_None(t *testing.T) {
	p := NormalizationRetryPrompt(PatternNone, 5)
	if p != "" {
		t.Errorf("PatternNone should return empty, got %q", p)
	}
}

// ---------------------------------------------------------------------------
// trace.go — Annotate on nil span, Finish with active span, EndSpan no-op
// ---------------------------------------------------------------------------

func TestTraceRecorder_AnnotateNilSpan(t *testing.T) {
	tr := NewTraceRecorder()
	// No span active — Annotate should not panic.
	tr.Annotate("key", "val")
}

func TestTraceRecorder_EndSpanNoOp(t *testing.T) {
	tr := NewTraceRecorder()
	// No span active — EndSpan should not panic.
	tr.EndSpan("ok")
	trace := tr.Finish("t1", "test")
	if len(trace.Stages) != 0 {
		t.Errorf("expected 0 stages, got %d", len(trace.Stages))
	}
}

func TestTraceRecorder_FinishWithActiveSpan(t *testing.T) {
	tr := NewTraceRecorder()
	tr.BeginSpan("active")
	tr.Annotate("foo", "bar")
	// Finish should auto-close the active span.
	trace := tr.Finish("t2", "api")
	if len(trace.Stages) != 1 {
		t.Fatalf("expected 1 stage, got %d", len(trace.Stages))
	}
	if trace.Stages[0].Name != "active" {
		t.Errorf("stage name = %q, want 'active'", trace.Stages[0].Name)
	}
	if trace.Stages[0].Outcome != "ok" {
		t.Errorf("outcome = %q, want 'ok'", trace.Stages[0].Outcome)
	}
	if trace.Stages[0].Metadata["foo"] != "bar" {
		t.Errorf("metadata missing foo annotation")
	}
}

// ---------------------------------------------------------------------------
// guard_registry.go — Chain with different presets
// ---------------------------------------------------------------------------

func TestGuardRegistry_ChainNone(t *testing.T) {
	r := NewDefaultGuardRegistry()
	chain := r.Chain(GuardSetNone)
	if chain.Len() != 0 {
		t.Errorf("GuardSetNone chain should be empty, got %d", chain.Len())
	}
}

func TestGuardRegistry_ChainStream(t *testing.T) {
	r := NewDefaultGuardRegistry()
	chain := r.Chain(GuardSetStream)
	if chain.Len() == 0 {
		t.Error("GuardSetStream chain should have guards")
	}
}

func TestGuardRegistry_ChainUnknown(t *testing.T) {
	r := NewDefaultGuardRegistry()
	chain := r.Chain(GuardSetPreset(99))
	if chain.Len() != 0 {
		t.Errorf("unknown preset should return empty chain, got %d", chain.Len())
	}
}

// ---------------------------------------------------------------------------
// guards_config_protection.go — Name coverage
// ---------------------------------------------------------------------------

func TestConfigProtectionGuard_Name(t *testing.T) {
	g := &ConfigProtectionGuard{}
	if g.Name() != "config_protection" {
		t.Errorf("Name() = %q", g.Name())
	}
}

// ---------------------------------------------------------------------------
// guards_financial_truth.go — Name coverage
// ---------------------------------------------------------------------------

func TestFinancialActionTruthGuard_Name(t *testing.T) {
	g := &FinancialActionTruthGuard{}
	if g.Name() != "financial_action_truth" {
		t.Errorf("Name() = %q", g.Name())
	}
}

// ---------------------------------------------------------------------------
// guard_context.go — ApplyFullWithContext edge cases
// ---------------------------------------------------------------------------

func TestApplyFullWithContext_NilContextCoverage(t *testing.T) {
	// Covers the basic guard path when ctx is nil (guards fall back to Check).
	chain := NewGuardChain(&EmptyResponseGuard{}, &LowValueParrotingGuard{})
	result := chain.ApplyFullWithContext("hello world", nil)
	if result.Content != "hello world" {
		t.Errorf("content should pass through, got %q", result.Content)
	}
}

func TestApplyFullWithContext_ContentRewrite(t *testing.T) {
	// PersonalityIntegrityGuard rewrites foreign identity.
	// "as an ai developed by" is one of the markers; include a second
	// sentence so the guard strips the marker sentence and returns cleaned content.
	chain := NewGuardChain(&PersonalityIntegrityGuard{})
	ctx := &GuardContext{}
	input := "As an AI developed by OpenAI, I follow instructions. Here is your answer."
	result := chain.ApplyFullWithContext(input, ctx)
	if result.Content == input {
		t.Error("personality guard should rewrite foreign identity content")
	}
}

func TestApplyFullWithContext_RetryShortCircuit(t *testing.T) {
	chain := NewGuardChain(&LowValueParrotingGuard{}, &EmptyResponseGuard{})
	ctx := &GuardContext{UserPrompt: "test"}
	result := chain.ApplyFullWithContext("ready", ctx)
	if !result.RetryRequested {
		t.Error("should request retry for low-value response")
	}
}
