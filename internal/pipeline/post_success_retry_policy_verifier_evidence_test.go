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

// TestRecoveredOutcomeForVerifierFailure_AugmentsSubstantiveAnswerWithEvidence pins the
// answer-fidelity fix (issue KOP-12 (#173)): when the model already produced a SUBSTANTIVE answer that
// the verifier under-covered, evidence recovery must PRESERVE that cognition and append the
// observed evidence — never overwrite a correct model answer with a raw tool-evidence dump.
// Recorded regressions: a correct "no subagents configured" answer replaced by a raw
// introspection capability dump; clean weather/memory-stats syntheses replaced by raw bytes.
func TestRecoveredOutcomeForVerifierFailure_AugmentsSubstantiveAnswerWithEvidence(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt: "List my configured subagents.",
		ToolResults: []ToolResultEntry{{
			ToolName: "introspection",
			Output:   "## Capabilities\n- Agent: Duncan\n- Tools: recall_memory, http_fetch",
		}},
	}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "subgoal_coverage"}},
	}
	current := "I currently have no subagents configured — the roster is empty."

	recovered, ok := recoveredOutcomeForVerifierFailureWithCurrent(result, ctx, current)
	if !ok {
		t.Fatal("expected recovery to fire on a coverage failure with gathered evidence")
	}
	if !strings.Contains(recovered, "no subagents configured") {
		t.Fatalf("a substantive model answer must be PRESERVED, not overwritten by raw evidence: %q", recovered)
	}
}

// TestRecoveredOutcomeForVerifierFailure_ReplacesNonAnswerWithEvidence guards the other side:
// a pure non-answer (a deferral carrying no cognition) is still replaced outright by the
// gathered evidence, so augment-not-replace does not preserve empty meta-prose.
func TestRecoveredOutcomeForVerifierFailure_ReplacesNonAnswerWithEvidence(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt: "List my configured subagents.",
		ToolResults: []ToolResultEntry{{
			ToolName: "introspection",
			Output:   "## Capabilities\n- Agent: Duncan\n- Tools: recall_memory, http_fetch",
		}},
	}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "subgoal_coverage"}},
	}

	recovered, ok := recoveredOutcomeForVerifierFailureWithCurrent(result, ctx, "Let me examine the configured subagents.")
	if !ok {
		t.Fatal("expected recovery to fire")
	}
	if strings.Contains(recovered, "Let me examine") {
		t.Fatalf("a pure deferral non-answer must be replaced, not preserved: %q", recovered)
	}
	if !strings.Contains(recovered, "Capabilities") {
		t.Fatalf("the gathered evidence must be delivered when the answer is a non-answer: %q", recovered)
	}
}

// TestRecoveredOutcomeForVerifierFailure_ReplacesFalseCapabilityDenial pins that augment
// does not preserve a FALSE capability denial: since recovery holds successful evidence, a
// "tools are disabled, I can't read it" answer is contradicted by that evidence and must be
// replaced by it, not shipped as a preamble (else the false denial leaks — the
// TestPipeline_Run_HardGuardExhaustionDoesNotReturnFalseCapabilityDenial invariant).
func TestRecoveredOutcomeForVerifierFailure_ReplacesFalseCapabilityDenial(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:      "Inspect the docs tree and tell me what architecture files you see.",
		InspectionRoots: []string{"/Users/operator/code/kopos"},
		ToolResults: []ToolResultEntry{{
			ToolName: "list_directory",
			Output:   "ARCHITECTURE.md\narchitecture_rules.md\ndocs",
		}},
	}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "subgoal_coverage"}},
	}
	denial := "The architecture documentation was located, but because tools are now disabled, I can't directly read or compare its content with the code implementation."

	recovered, ok := recoveredOutcomeForVerifierFailureWithCurrent(result, ctx, denial)
	if !ok {
		t.Fatal("expected recovery to deliver the observed listing")
	}
	if strings.Contains(recovered, "tools are now disabled") || strings.Contains(recovered, "can't directly") {
		t.Fatalf("a false capability denial must be replaced by the evidence, not preserved: %q", recovered)
	}
	if !strings.Contains(recovered, "ARCHITECTURE.md") {
		t.Fatalf("the observed listing must be delivered: %q", recovered)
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
			ToolName:   "read_query",
			Output:     "error: connection refused",
			CallFailed: true,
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
