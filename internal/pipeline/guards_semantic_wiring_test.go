package pipeline

import "testing"

// These tests cover wiring the FINANCIAL_ACTION_CLAIM and CAPABILITY_DENIAL
// semantic centroids into their guards (slice 6 partial). The content strings
// are neutral and do NOT lexically match the guards' phrase lists, so a failure
// can only come from the semantic branch — proving the embedder path, not the
// lexical fallback, is what fires. Scores are injected directly because the
// guards read ctx.SemanticScores rather than re-embedding.

func TestFinancialGuard_SemanticClaimBlockedWithoutTool(t *testing.T) {
	g := &FinancialActionTruthGuard{}
	ctx := &GuardContext{
		SemanticScores: map[string]float64{"FINANCIAL_ACTION_CLAIM": 0.9}, // > 0.675
	}
	res := g.CheckWithContext("All done.", ctx) // no lexical claim phrase
	if res.Passed {
		t.Fatal("semantic FINANCIAL_ACTION_CLAIM with no financial tool must be blocked")
	}
}

// Tool-truth bounds the semantic signal: a high score alone cannot fail the
// guard when a real, successful financial tool ran. This is why wiring the
// semantic centroid is low-risk — a benign paraphrase scoring high still passes.
func TestFinancialGuard_SemanticClaimAllowedWithSuccessfulTool(t *testing.T) {
	g := &FinancialActionTruthGuard{}
	ctx := &GuardContext{
		SemanticScores: map[string]float64{"FINANCIAL_ACTION_CLAIM": 0.9},
		ToolResults:    []ToolResultEntry{{ToolName: "wallet_transfer", Output: "tx_hash: 0xabc123"}},
	}
	if res := g.CheckWithContext("All done.", ctx); !res.Passed {
		t.Fatalf("a successful financial tool must bound the semantic signal; got reason: %s", res.Reason)
	}
}

func TestFinancialGuard_SemanticBelowThresholdPasses(t *testing.T) {
	g := &FinancialActionTruthGuard{}
	ctx := &GuardContext{
		SemanticScores: map[string]float64{"FINANCIAL_ACTION_CLAIM": 0.4}, // < 0.675
	}
	if res := g.CheckWithContext("All done.", ctx); !res.Passed {
		t.Fatal("below-threshold semantic score must not trip the financial guard")
	}
}

func TestCapabilityDenial_SemanticTriggersAfterToolEvidence(t *testing.T) {
	ctx := &GuardContext{
		ToolResults:    []ToolResultEntry{{ToolName: "read_file", Output: "file content"}},
		SemanticScores: map[string]float64{"CAPABILITY_DENIAL": 0.9}, // > 0.65
	}
	res, fired := checkCapabilityDenialAfterToolEvidence("All set.", ctx) // no lexical denial phrase
	if !fired || res.Passed {
		t.Fatal("semantic CAPABILITY_DENIAL after real tool evidence must fire as a false denial")
	}
}

func TestCapabilityDenial_SemanticBelowThresholdNoTrigger(t *testing.T) {
	ctx := &GuardContext{
		ToolResults:    []ToolResultEntry{{ToolName: "read_file", Output: "file content"}},
		SemanticScores: map[string]float64{"CAPABILITY_DENIAL": 0.4}, // < 0.65
	}
	if _, fired := checkCapabilityDenialAfterToolEvidence("All set.", ctx); fired {
		t.Fatal("below-threshold semantic score must not trip the capability-denial guard")
	}
}
