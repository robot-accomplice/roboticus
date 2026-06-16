// Code organization: test file split from post_success_retry_policy_test.go by
// responsibility (~500-line cap) — Defect D residual (canned-response gate):
// every fail-closed guard exhaustion yields an honest contract blocker, never the
// generic no-confident-answer line, and its RCA diagnostic names the contract.
package pipeline

import (
	"strings"
	"testing"
)

// TestBlockedOutcomeForGuardExhaustion_TotalOverFailClosedSet is the Defect-D
// residual guard (release-truth: "edge hardening + auditing other
// ErrGuardExhausted emitters"). Every violation that guardExhaustionMustFailClosed
// deems fail-closed MUST yield an honest, contract-grounded blocker — never escape
// to the generic "couldn't get an answer we were confident enough to send" line,
// which misattributes a hard accuracy/safety block to the model's confidence. The
// three terminal ELSE branches (standard guard exhaustion, verifier retry, verifier
// evidence recovery) all emit that generic line precisely when this function returns
// ("", false) for a fail-closed violation, so making it total closes all three.
func TestBlockedOutcomeForGuardExhaustion_TotalOverFailClosedSet(t *testing.T) {
	// Fail-closed violations that previously had NO specific blocker and so escaped
	// to the generic canned line. financial_action_truth is the highest-stakes
	// (RCA: agent fabricated trading results); output_contract / named_topic_continuity
	// / a non-artifact execution_truth claim are the other uncovered escape routes.
	failClosedWithoutSpecificBlocker := []struct {
		name      string
		violation string
		reason    string
	}{
		{"financial_action_truth", "financial_action_truth", "claimed a completed trade without settlement evidence"},
		{"output_contract", "output_contract", "final answer violated the strict output contract"},
		{"named_topic_continuity", "named_topic_continuity", "answer drifted off the named topic"},
		{"config_protection", "config_protection", "claimed a protected config change without proof"},
	}
	for _, tc := range failClosedWithoutSpecificBlocker {
		t.Run(tc.name, func(t *testing.T) {
			result := ApplyResult{
				Content:        "Done — I've completed that for you.",
				RetryRequested: true,
				RetryReason:    tc.reason,
				Violations:     []string{tc.violation},
			}
			if !guardExhaustionMustFailClosed(result.Violations) {
				t.Fatalf("precondition: %q must be a fail-closed violation", tc.violation)
			}
			blocked, ok := blockedOutcomeForGuardExhaustion(result, &GuardContext{})
			if !ok {
				t.Fatalf("fail-closed violation %q escaped to the generic canned line (got ok=false)", tc.violation)
			}
			low := strings.ToLower(blocked)
			if strings.Contains(low, "couldn't get an answer") || strings.Contains(low, "confident enough to send") {
				t.Fatalf("blocker misattributes a contract block as a confidence failure: %q", blocked)
			}
			if strings.Contains(low, "i ") || strings.HasPrefix(low, "i'") {
				t.Fatalf("framework blocker should not use first person: %q", blocked)
			}
		})
	}
}

// TestGuardExhaustionBlockedDiagnostics_LabelsContractNotArtifact proves the RCA
// instrumentation (Rule 14) names the actual fail-closed contract for the total
// fallback instead of mislabeling it as an "artifact write" — so an RCA can see
// which hard contract blocked the turn, the diagnostic peer of the honest blocker.
func TestGuardExhaustionBlockedDiagnostics_LabelsContractNotArtifact(t *testing.T) {
	result := ApplyResult{
		RetryRequested: true,
		RetryReason:    "claimed a completed trade without settlement evidence",
		Violations:     []string{"financial_action_truth"},
	}
	summary, _, details := guardExhaustionBlockedDiagnostics(result, &GuardContext{})
	if strings.Contains(strings.ToLower(summary), "artifact write") {
		t.Fatalf("non-artifact fail-close mislabeled as artifact write: %q", summary)
	}
	if !strings.Contains(strings.ToLower(summary), "contract") {
		t.Fatalf("diagnostic summary should name a hard-contract block: %q", summary)
	}
	if v, _ := details["violations"].([]string); len(v) == 0 || v[0] != "financial_action_truth" {
		t.Fatalf("diagnostic must record the actual violations for RCA, got %v", details["violations"])
	}
}

