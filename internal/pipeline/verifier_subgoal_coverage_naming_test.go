package pipeline

import (
	"strings"
	"testing"
)

// TestVerifyCoverageAndPolicy_SubgoalCoverageNamesUncovered pins the fix for the
// continuity_after_blocked_execution RCA: the subgoal_coverage verifier issue must
// NAME the uncovered subgoal, not just report a count. Recorded-state proof: the
// model produced an answer covering 1/2 requested parts; the verifier detected it
// and retried, but the retry feedback was only "covered 1/2 requested parts" (a
// count), so the model could not target the missing part and the bounded retry
// failed both attempts. Naming the uncovered part makes the retry actionable.
func TestVerifyCoverageAndPolicy_SubgoalCoverageNamesUncovered(t *testing.T) {
	ctx := VerificationContext{
		Subgoals: []string{
			"return to the continuity-under-interruption topic",
			"state whether the blocked write changed the recommendation",
		},
	}
	// Covers subgoal 1 (the named topic) but NOT subgoal 2 (the blocked-write effect).
	content := "the continuity-under-interruption concern is about preserving in-flight state."
	result := VerificationResult{Passed: true}
	verifyCoverageAndPolicy(ctx, strings.ToLower(content), false, &result)

	var detail string
	for _, iss := range result.Issues {
		if iss.Code == "subgoal_coverage" {
			detail = iss.Detail
		}
	}
	if detail == "" {
		t.Fatalf("expected a subgoal_coverage issue, got issues=%+v", result.Issues)
	}
	// Actionable-retry contract: the detail must name the uncovered subgoal, not
	// just the count, so the model's retry can target the specific missing part.
	if !strings.Contains(strings.ToLower(detail), "blocked write") &&
		!strings.Contains(strings.ToLower(detail), "recommendation") {
		t.Fatalf("subgoal_coverage detail must name the uncovered subgoal for an actionable retry, got: %q", detail)
	}
}

// TestVerifyCoverageAndPolicy_DoesNotNameFrameworkScaffold pins the leak fix: a
// continuation-turn subgoal that is framework scaffolding ("Current-turn
// continuation context") must NOT be echoed into the subgoal_coverage retry
// detail, or it leaks into the durable/mined transcript that
// assertNoFrameworkContinuationScaffold bans. The genuine user-requested part is
// still named; the scaffold is counted toward coverage but withheld from text.
func TestVerifyCoverageAndPolicy_DoesNotNameFrameworkScaffold(t *testing.T) {
	ctx := VerificationContext{
		Subgoals: []string{
			"Current-turn continuation context",
			"tell me if you have any suggestions",
		},
	}
	// Covers neither part, so both are uncovered.
	content := "I inspected the directory and found several folders."
	result := VerificationResult{Passed: true}
	verifyCoverageAndPolicy(ctx, strings.ToLower(content), false, &result)

	var detail string
	for _, iss := range result.Issues {
		if iss.Code == "subgoal_coverage" {
			detail = iss.Detail
		}
	}
	if detail == "" {
		t.Fatalf("expected a subgoal_coverage issue, got issues=%+v", result.Issues)
	}
	if strings.Contains(strings.ToLower(detail), "current-turn continuation context") {
		t.Fatalf("framework scaffold leaked into subgoal_coverage detail: %q", detail)
	}
	if !strings.Contains(strings.ToLower(detail), "suggestions") {
		t.Fatalf("genuine user-requested part should still be named, got: %q", detail)
	}
}
