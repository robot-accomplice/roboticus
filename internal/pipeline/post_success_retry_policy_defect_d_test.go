// Code organization: test file split from post_success_retry_policy_test.go by
// responsibility (~500-line cap) — Defect D residual (canned-response gate):
// every fail-closed guard exhaustion yields an honest contract blocker, never the
// generic no-confident-answer line, and its RCA diagnostic names the contract.
package pipeline

import (
	"strings"
	"testing"
)

// TestBlockedOutcomeForGuardExhaustion_OverFailClosedDeliversContent pins F25
// (operator: "no canned messages"). This REVERSES the prior Defect-D design: a
// fail-closed exhaustion with NO specific honest blocker used to substitute a canned
// non-answer ("We held this back ... try again/rephrase") for a successfully-generated
// answer — the answer-fidelity / guard-over-rejection violation the design exists to
// prevent. blockedOutcomeForGuardExhaustion now returns ("", false) for that catch-all
// set, so the three terminal callers DELIVER the model's content instead of withholding
// it. financial_action_truth / action_verification also deliver content here: genuine
// fabrication safety is a generation-time SHAPING concern, not a terminal canned
// substitution (operator-directed; the load-bearing safety moves to generation time).
func TestBlockedOutcomeForGuardExhaustion_OverFailClosedDeliversContent(t *testing.T) {
	// Violations in the fail-closed set that have NO more-specific honest blocker, so
	// they hit the catch-all (output_contract / artifact / introspection-only keep
	// their own specific honest messages and are intentionally excluded).
	catchAllFailClosed := []string{"financial_action_truth", "action_verification", "config_protection"}
	for _, v := range catchAllFailClosed {
		t.Run(v, func(t *testing.T) {
			result := ApplyResult{
				Content:        "Here is the answer to your question.",
				RetryRequested: true,
				RetryReason:    "exhausted bounded retries against the contract",
				Violations:     []string{v},
			}
			if !guardExhaustionMustFailClosed(result.Violations) {
				t.Fatalf("precondition: %q must be a fail-closed violation", v)
			}
			if _, ok := blockedOutcomeForGuardExhaustion(result, &GuardContext{}); ok {
				t.Fatalf("F25: %q must NOT substitute a canned blocker (got ok=true) — deliver the model's content", v)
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
