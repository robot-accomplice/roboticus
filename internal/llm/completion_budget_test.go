package llm

import "testing"

// TestApplyExecutingModelBudget_RaisesFloorForLargerFallbackWindow is the core Root-1 fix:
// the pre-routing budget is computed against the PRIMARY model, so a turn that falls back to a
// larger-window model arrives with a MaxTokens floored to MinCompletionBudget (the chopped-
// mid-message symptom). The per-attempt recompute against the EXECUTING model's real window
// must raise the budget to that model's headroom.
func TestApplyExecutingModelBudget_RaisesFloorForLargerFallbackWindow(t *testing.T) {
	req := &Request{
		AutoCompletionBudget: true,
		MaxTokens:            MinCompletionBudget, // the wrong-window floor
		Messages:             []Message{{Role: "user", Content: "hello there"}},
	}
	applyExecutingModelBudget(req, "anthropic/claude-sonnet-5")
	want := CompletionBudgetForWindow(ContextWindowForModel("anthropic/claude-sonnet-5"), sumRequestMessageTokens(req.Messages))
	if want <= MinCompletionBudget {
		t.Fatalf("test setup: claude window should give budget > floor, got %d", want)
	}
	if req.MaxTokens != want {
		t.Fatalf("budget not recomputed to executing model's window: got %d, want %d", req.MaxTokens, want)
	}
}

// TestApplyExecutingModelBudget_ClampsDownForSmallerFallback: a big pre-routing budget (against a
// big Primary) executing on a small-window model must clamp DOWN so max_tokens cannot overflow
// the small model and force a provider-side truncation.
func TestApplyExecutingModelBudget_ClampsDownForSmallerFallback(t *testing.T) {
	const big = 100000
	req := &Request{AutoCompletionBudget: true, MaxTokens: big, Messages: []Message{{Role: "user", Content: "x"}}}
	applyExecutingModelBudget(req, "google/gemma-2") // gemma window is 8192
	if req.MaxTokens >= big {
		t.Fatalf("budget not clamped down for small-window fallback: got %d, want < %d", req.MaxTokens, big)
	}
}

// TestApplyExecutingModelBudget_RespectsExplicitCap: a request that did NOT opt into
// auto-budgeting (an explicit cap like the image-description 512) is never touched.
func TestApplyExecutingModelBudget_RespectsExplicitCap(t *testing.T) {
	req := &Request{AutoCompletionBudget: false, MaxTokens: 512, Messages: []Message{{Role: "user", Content: "x"}}}
	applyExecutingModelBudget(req, "anthropic/claude-sonnet-5")
	if req.MaxTokens != 512 {
		t.Fatalf("explicit cap clobbered: got %d, want 512", req.MaxTokens)
	}
}

// TestApplyExecutingModelBudget_UnknownWindowLeavesBudget: executing on a model with no known
// window leaves the pre-routing budget as-is rather than guessing a window that might overflow.
func TestApplyExecutingModelBudget_UnknownWindowLeavesBudget(t *testing.T) {
	req := &Request{AutoCompletionBudget: true, MaxTokens: 4096, Messages: []Message{{Role: "user", Content: "x"}}}
	applyExecutingModelBudget(req, "some-unlisted-model")
	if req.MaxTokens != 4096 {
		t.Fatalf("unknown-window budget changed: got %d, want 4096", req.MaxTokens)
	}
}
