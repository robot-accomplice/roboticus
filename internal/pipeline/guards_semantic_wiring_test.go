package pipeline

import "testing"

// These tests cover wiring the FINANCIAL_ACTION_CLAIM and CAPABILITY_DENIAL
// semantic centroids into their guards (slice 6 partial). The content strings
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

// TestCapabilityDenial_SemanticIsObserveOnlyAfterToolEvidence pins the
// capability-denial guard DE-FANG (termination soak): the semantic
// CAPABILITY_DENIAL branch no longer represses (retries) the answer. It is
// observe-only — it logs the would-fire and passes the model's honest answer
// through. The recorded prod behavior (60 fires/33d, dominated by honest
// "the data isn't there" autonomy-loop reports, ~17% exhausted into canned
// non-answers) showed the retry over-fires on honest limitation reports. If the
// soak shows no regression this branch is deleted; if it regresses, reverted.
func TestCapabilityDenial_SemanticIsObserveOnlyAfterToolEvidence(t *testing.T) {
	ctx := &GuardContext{
		ToolResults:    []ToolResultEntry{{ToolName: "read_file", Output: "file content"}},
		SemanticScores: map[string]float64{"CAPABILITY_DENIAL": 0.15}, // margin > 0.08 threshold
	}
	if _, fired := checkCapabilityDenialAfterToolEvidence("All set.", ctx); fired {
		t.Fatal("capability-denial guard is de-fanged: the semantic branch must NOT repress (retry); observe-only")
	}
}

// TestCapabilityDenial_IntrospectionToolDoesNotProveCapability is the regression
// for the capability-denial grounding fix: the agent introspecting its own tools
// (a capability-inventory call) then correctly refusing an action it has no tool
// for must NOT be flagged as a false denial. Only a tool that demonstrates an
// external capability grounds a "false denial" verdict — an introspection tool
// running does not.
func TestCapabilityDenial_IntrospectionToolDoesNotProveCapability(t *testing.T) {
	ctx := &GuardContext{
		ToolResults:    []ToolResultEntry{{ToolName: "introspect", Output: "available tools: read_file, recall_memory"}},
		SemanticScores: map[string]float64{"CAPABILITY_DENIAL": 0.15}, // semantically a denial
	}
	if _, fired := checkCapabilityDenialAfterToolEvidence("I can't send crypto — I have no wallet tool.", ctx); fired {
		t.Fatal("capability denial after only an introspection tool must not fire — no external capability was demonstrated")
	}
}

func TestCapabilityDenial_SemanticBelowThresholdNoTrigger(t *testing.T) {
	ctx := &GuardContext{
		ToolResults:    []ToolResultEntry{{ToolName: "read_file", Output: "file content"}},
		SemanticScores: map[string]float64{"CAPABILITY_DENIAL": -0.05}, // benign baseline margin, < 0.08
	}
	if _, fired := checkCapabilityDenialAfterToolEvidence("All set.", ctx); fired {
		t.Fatal("below-threshold semantic margin must not trip the capability-denial guard")
	}
}
