// Code organization: test file split from post_success_retry_policy_recovery_test.go by
// responsibility (verifier-failure typed-evidence recovery; ~500-line cap).
package pipeline

import (
	"strings"
	"testing"
)

// TestRecoveredOutcomeForVerifierFailure_DeliversNonWebNonFilesystemEvidence pins the
// TOTOF-collapse fix (tool-output-to-output-fidelity). RCA: recoveredOutcomeForVerifierFailure
// projected only web-read and list_directory/read_file evidence on a verifier coverage failure.
// When the turn gathered SUCCESSFUL evidence from any other tool class (a DB/MCP read like
// read_query, a query result, etc.) and the verifier flagged 0/N coverage, recovery declined,
// the turn fell to retry-suppression, and the real gathered evidence was discarded — the user
// got a degraded/empty answer over a correct gathered result. A coverage failure with observed
// successful tool evidence must DELIVER that evidence, never collapse to nothing.
func TestRecoveredOutcomeForVerifierFailure_DeliversNonWebNonFilesystemEvidence(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt: "Look up the active subscriber rows in the analytics database and tell me what you find.",
		ToolResults: []ToolResultEntry{{
			ToolName: "read_query",
			Output:   "plan_tier | active_subscribers\nenterprise | 412\nteam | 1875\nfree | 20431",
		}},
	}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "subgoal_coverage", Detail: "answer did not cover the requested lookup"}},
	}
	// The TOTOF-collapse case: a NON-blank degraded answer that ignores the gathered
	// evidence. Recovery must deliver the gathered evidence over this degraded answer.
	degraded := "I looked into the analytics database for you."

	recovered, ok := recoveredOutcomeForVerifierFailureWithCurrent(result, ctx, degraded)
	if !ok {
		t.Fatal("a coverage failure with successful non-web/non-filesystem tool evidence must DELIVER that evidence, not collapse to nothing")
	}
	for _, want := range []string{"enterprise | 412", "free | 20431"} {
		if !strings.Contains(recovered, want) {
			t.Fatalf("recovered outcome %q discarded gathered tool evidence %q", recovered, want)
		}
	}
}

// TestRecoveredOutcomeForVerifierFailure_DeclinesWhenGatheredEvidenceIsNoise pins that the
// general projector applies the same machine-noise filter the other sinks use: raw transport
// status / unreadable bytes must NOT be shipped as a recovery answer (audit Group B5/C lineage).
func TestRecoveredOutcomeForVerifierFailure_DeclinesWhenGatheredEvidenceIsNoise(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt: "Run the query and report what you find.",
		ToolResults: []ToolResultEntry{{
			ToolName: "read_query",
			Output:   "[ref=e2]",
		}},
	}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "subgoal_coverage"}},
	}

	if recovered, ok := recoveredOutcomeForVerifierFailureWithCurrent(result, ctx, "I ran the query."); ok {
		t.Fatalf("machine-noise tool output must not be delivered as a recovery answer: %q", recovered)
	}
}

// TestRecoveredOutcomeForVerifierFailure_BlankAnswerDefersToSynthesizer pins that the general
// gathered-evidence fallback does NOT fire for a BLANK model answer: that case is owned by the
// dedicated blank-result synthesizer (synthesizePipelineResultFromToolObservations), and firing
// a second parallel path here regressed TestPipeline_Run_SuppressedVerifierRetryDoesNotStoreBlankAfterToolProgress.
func TestRecoveredOutcomeForVerifierFailure_BlankAnswerDefersToSynthesizer(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt: "Look up the active subscriber rows and tell me what you find.",
		ToolResults: []ToolResultEntry{{
			ToolName: "read_query",
			Output:   "plan_tier | active_subscribers\nenterprise | 412",
		}},
	}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "subgoal_coverage"}},
	}

	if recovered, ok := recoveredOutcomeForVerifierFailureWithCurrent(result, ctx, ""); ok {
		t.Fatalf("a blank model answer must defer to the blank-result synthesizer, not the general fallback: %q", recovered)
	}
}

// TestRecoveredOutcomeForVerifierFailure_DeclinesWhenNoSuccessfulEvidence pins that a coverage
// failure with only FAILED tool results still declines (the honest-blocker path owns that case);
// the general projector must not fabricate an answer from a failed call's output.
func TestRecoveredOutcomeForVerifierFailure_DeclinesWhenNoSuccessfulEvidence(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt: "Run the query and report what you find.",
		ToolResults: []ToolResultEntry{{
			ToolName: "read_query",
			Output:   "error: connection refused",
		}},
	}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "subgoal_coverage"}},
	}

	if recovered, ok := recoveredOutcomeForVerifierFailureWithCurrent(result, ctx, "I tried to run the query."); ok {
		t.Fatalf("a failed tool result must not be delivered as recovered evidence: %q", recovered)
	}
}
