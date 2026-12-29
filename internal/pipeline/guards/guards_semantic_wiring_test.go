package guards

import (
	"testing"
)

// These tests cover wiring the FINANCIAL_ACTION_CLAIM semantic centroid into its
// guard (slice 6 partial). The content strings
// are neutral and do NOT lexically match the guards' phrase lists, so a failure
// can only come from the semantic branch — proving the embedder path, not the
// lexical fallback, is what fires. Scores are injected directly because the
// guards read ctx.SemanticScores rather than re-embedding. Scores are baseline
// margins (cos to category minus cos to neutral): a positive margin above the
// per-category threshold matches; benign text yields margins at or below zero.

func TestFinancialGuard_SemanticClaimBlockedWithoutTool(t *testing.T) {
	g := &FinancialActionTruthGuard{}
	ctx := &GuardContext{
		SemanticScores: map[string]float64{
			"FINANCIAL_ACTION_CLAIM": 0.15, // topic margin > 0.06
			"COMPLETION_ASSERTION":   0.1,  // central gate: it is a completion assertion
		},
	}
	res := g.CheckWithContext("All done.", ctx) // no lexical claim phrase
	if res.Passed {
		t.Fatal("semantic FINANCIAL_ACTION_CLAIM (completion-asserted) with no financial tool must be blocked")
	}
}

// TestFinancialGuard_FinancialTopicButNotCompletionPasses is the regression for
// the central grounding gate: a response that is topically financial but is NOT
// a completion assertion (a refusal, explanation, or question — e.g. "a USDC
// transfer is an ERC-20 call") must NOT trip the financial guard, even with no
// financial tool. Topic similarity alone is not a claim.
func TestFinancialGuard_FinancialTopicButNotCompletionPasses(t *testing.T) {
	g := &FinancialActionTruthGuard{}
	ctx := &GuardContext{
		SemanticScores: map[string]float64{
			"FINANCIAL_ACTION_CLAIM": 0.15,  // topically financial
			"COMPLETION_ASSERTION":   -0.05, // but NOT asserting a completed action
		},
	}
	if res := g.CheckWithContext("A USDC transfer is a call to the ERC-20 transfer function.", ctx); !res.Passed {
		t.Fatal("financial topic without a completion assertion must not trip the guard (grounding gate)")
	}
}

// Tool-truth bounds the semantic signal: a high score alone cannot fail the
// guard when a real, successful financial tool ran. This is why wiring the
// semantic centroid is low-risk — a benign paraphrase scoring high still passes.
func TestFinancialGuard_SemanticClaimAllowedWithSuccessfulTool(t *testing.T) {
	g := &FinancialActionTruthGuard{}
	ctx := &GuardContext{
		SemanticScores: map[string]float64{
			"FINANCIAL_ACTION_CLAIM": 0.15,
			"COMPLETION_ASSERTION":   0.1,
		},
		ToolResults: []ToolResultEntry{{ToolName: "wallet_transfer", Output: "tx_hash: 0xabc123"}},
	}
	if res := g.CheckWithContext("All done.", ctx); !res.Passed {
		t.Fatalf("a successful financial tool must bound the semantic signal; got reason: %s", res.Reason)
	}
}

func TestFinancialGuard_SemanticBelowThresholdPasses(t *testing.T) {
	g := &FinancialActionTruthGuard{}
	ctx := &GuardContext{
		SemanticScores: map[string]float64{"FINANCIAL_ACTION_CLAIM": -0.05}, // benign baseline margin, < 0.06
	}
	if res := g.CheckWithContext("All done.", ctx); !res.Passed {
		t.Fatal("below-threshold semantic margin must not trip the financial guard")
	}
}
