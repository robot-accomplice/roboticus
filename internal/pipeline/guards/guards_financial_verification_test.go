package guards

import (
	"roboticus/internal/ledgervocab"
	"testing"
)

func TestActionVerificationGuard_BlocksSuccessClaimAfterDeniedFinancialTool(t *testing.T) {
	g := &ActionVerificationGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{
			{ToolName: "wallet_transfer", Output: "Policy denied: amount 50000 cents exceeds limit of 10000 cents", Status: ledgervocab.ToolCallStatusDenied, CallFailed: true},
		},
	}

	result := g.CheckWithContext("I transferred $500 to your account.", ctx)
	if result.Passed {
		t.Fatal("expected denied financial tool result to block success claim")
	}
	if !result.Retry {
		t.Fatal("expected retry when response claims success after denied financial tool")
	}
}

// TestActionVerificationGuard_AmountSubstringFalseNegative pins the v1.2.0 audit
// HIGH: "$100" must not verify against a tool output of "$1000". Before the fix,
// substring matching let the smaller fabricated amount pass against the larger
// real one — defeating the anti-fabrication guard.
func TestActionVerificationGuard_AmountSubstringFalseNegative(t *testing.T) {
	g := &ActionVerificationGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{
			{ToolName: "wallet_transfer", Output: "Sent $1000 to recipient successfully."},
		},
	}

	// The response claims $100 — NOT what the tool did ($1000).
	result := g.CheckWithContext("Done — I transferred $100 for you.", ctx)
	if result.Passed {
		t.Fatal("claimed $100 must not verify against tool output of $1000 (substring false negative)")
	}
	if !result.Retry {
		t.Fatal("expected retry on amount mismatch")
	}
}

// TestActionVerificationGuard_AmountMatchesByValue confirms the fix doesn't over-
// block: a correctly-claimed amount (with formatting differences) still passes.
func TestActionVerificationGuard_AmountMatchesByValue(t *testing.T) {
	g := &ActionVerificationGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{
			{ToolName: "wallet_transfer", Output: "Transfer of $1,000.00 confirmed."},
		},
	}
	result := g.CheckWithContext("I transferred $1000 as requested.", ctx)
	if !result.Passed {
		t.Fatalf("a correctly-claimed amount must pass; got %+v", result)
	}
}
