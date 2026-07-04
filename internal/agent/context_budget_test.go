package agent

import (
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// completionBudget bounds max_tokens to the real answer headroom so a thinking model
// cannot run generation to the full window before answering. Unknown window → no cap;
// known window → window − input − margin; a tight window floors to a usable answer budget.
func TestCompletionBudget(t *testing.T) {
	noWindow := NewContextBuilder(ContextConfig{CharsPerToken: 4})
	if got := noWindow.completionBudget(nil); got != 0 {
		t.Fatalf("unknown window must yield no cap (0), got %d", got)
	}

	cb := NewContextBuilder(ContextConfig{ModelContextWindow: 16384, CharsPerToken: 4})
	msgs := []llm.Message{{Content: strings.Repeat("x", 4000)}}
	input := cb.sumMessageTokens(msgs)
	if want, got := 16384-input-completionSafetyMargin, cb.completionBudget(msgs); got != want {
		t.Fatalf("completionBudget = %d, want %d (window-input-margin)", got, want)
	}

	tight := NewContextBuilder(ContextConfig{ModelContextWindow: 600, CharsPerToken: 4})
	if got := tight.completionBudget(msgs); got != minCompletionBudget {
		t.Fatalf("tight window must floor to minCompletionBudget (%d), got %d", minCompletionBudget, got)
	}
}

func TestResidentMemoryCap_DoesNotScaleWithLargeWindow(t *testing.T) {
	// At a small budget the legacy budget/4 share applies.
	if got := residentMemoryCap(8000); got != 2000 {
		t.Errorf("residentMemoryCap(8000) = %d, want 2000", got)
	}
	// At a large model-window budget the fixed ceiling caps it — the window is
	// for conversation/evidence, not bulk memory (would be budget/4=12288).
	if got := residentMemoryCap(49152); got != residentMemoryCeiling {
		t.Errorf("residentMemoryCap(49152) = %d, want ceiling %d", got, residentMemoryCeiling)
	}
}

func TestEffectiveBudget_DerivesFromModelWindow(t *testing.T) {
	tiers := &core.ContextBudgetConfig{L0: 8000, L1: 8000, L2: 16000, L3: 32000}

	cases := []struct {
		name     string
		cfg      ContextConfig
		wantBudg int
	}{
		{
			// A known large window drives the budget off the model, not the
			// fixed tier — this is the fix for 8k-on-128k starvation.
			name:     "large window overrides small tier",
			cfg:      ContextConfig{BudgetConfig: tiers, BudgetTier: 1, ModelContextWindow: 128000, InputBudgetFraction: 0.75},
			wantBudg: 96000,
		},
		{
			// Fraction defaults to 0.75 when unset.
			name:     "fraction defaults",
			cfg:      ContextConfig{BudgetConfig: tiers, BudgetTier: 1, ModelContextWindow: 65536},
			wantBudg: 49152,
		},
		{
			// Unknown window (0) falls back to the configured tier — backward
			// compatible, never over-estimates.
			name:     "unknown window falls back to tier",
			cfg:      ContextConfig{BudgetConfig: tiers, BudgetTier: 1, ModelContextWindow: 0},
			wantBudg: 8000,
		},
		{
			// A genuinely small model gets a budget below the old tier — correct,
			// since 8000 input would leave no output headroom on an 8192 window.
			name:     "small window is not floored up",
			cfg:      ContextConfig{BudgetConfig: tiers, BudgetTier: 1, ModelContextWindow: 8192},
			wantBudg: 6144,
		},
	}
	for _, c := range cases {
		if got := c.cfg.effectiveBudget(); got != c.wantBudg {
			t.Errorf("%s: effectiveBudget() = %d, want %d", c.name, got, c.wantBudg)
		}
	}
}
