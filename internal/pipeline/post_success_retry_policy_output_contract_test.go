package pipeline

import (
	"strings"
	"testing"
)

// TestBlockedOutcome_OutputContractNamesTheRequirement pins the operator directive
// (v1.3.4): when an output_contract contract fails closed, the message must NAME what
// the contract required, not fall to the generic "we held this back" canned line.
// output_contract is intentionally non-forgivable (its boundaries are absolute), so the
// grounding-judge path does not reach it; this is purely the fail-closed MESSAGE. A
// systemic reconsideration of output_contract's absoluteness / the broader canned
// substitution is roadmapped for the next point release, not done here.
func TestBlockedOutcome_OutputContractNamesTheRequirement(t *testing.T) {
	res := ApplyResult{
		RetryRequested: true,
		Violations:     []string{"output_contract"},
		RetryReason:    "blocked-interruption follow-up omitted the blocked execution impact",
	}
	out, ok := blockedOutcomeForGuardExhaustion(res, &GuardContext{})
	if !ok {
		t.Fatal("output_contract exhaustion should still produce a blocked outcome")
	}
	if strings.Contains(strings.ToLower(out), "held this back") {
		t.Fatalf("output_contract block must NOT use the generic canned line, got: %q", out)
	}
	if !strings.Contains(strings.ToLower(out), "blocked write") {
		t.Fatalf("output_contract block must name the contract requirement (blocked-write impact), got: %q", out)
	}

	// A generic output_contract reason still names the shape, not the canned line.
	generic := ApplyResult{
		RetryRequested: true,
		Violations:     []string{"output_contract: x"},
		RetryReason:    "final answer exceeded the one-sentence reply contract",
	}
	out2, ok2 := blockedOutcomeForGuardExhaustion(generic, &GuardContext{})
	if !ok2 || strings.Contains(strings.ToLower(out2), "held this back") {
		t.Fatalf("generic output_contract block must name the shape, not the canned line, got: %q", out2)
	}
}
